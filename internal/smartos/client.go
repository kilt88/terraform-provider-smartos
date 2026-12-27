package smartos

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"net"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/google/uuid"
)

// ErrNotFound is returned when a VM or image does not exist on the node.
var ErrNotFound = errors.New("not found")

// Client manages VMs and images on SmartOS nodes through a Runner.
type Client struct {
	Runner Runner

	mu       sync.Mutex
	nodeInfo map[string]NodeInfo
}

// Image identifies an image installed on, or available to, a node.
type Image struct {
	UUID    string
	Name    string
	Version string
	// Type is the manifest's type: zone-dataset, lx-dataset, zvol and so on.
	Type string
	// PublishedAt is the manifest's published_at, an RFC 3339 time, or "".
	PublishedAt string
}

// ImageQuery selects an image by name and either an exact version or the
// most recently published one, optionally of one type.
type ImageQuery struct {
	Name, Version, Type string
	MostRecent          bool
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

// NamePattern matches host and domain names: letters, digits and hyphens, in
// labels separated by dots.
var NamePattern = regexp.MustCompile(`^[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?(\.[a-zA-Z0-9]([a-zA-Z0-9-]{0,61}[a-zA-Z0-9])?)*$`)

// ValidDomain reports whether s is a domain name.
func ValidDomain(s string) bool { return len(s) <= 253 && NamePattern.MatchString(s) }

// ValidUUID reports whether s is a lower-case UUID as vmadm prints them.
func ValidUUID(s string) bool { return uuidPattern.MatchString(s) }

func shellQuote(s string) string {
	return "'" + strings.ReplaceAll(s, "'", `'"'"'`) + "'"
}

func (c *Client) run(ctx context.Context, node, command string, stdin []byte) ([]byte, error) {
	stdout, _, err := c.Runner.Run(ctx, node, command, stdin)
	return stdout, err
}

// CreateMachine creates a VM, importing its images first, and returns its
// UUID. The UUID is chosen here and sent to vmadm, so that a VM left behind
// by a failed create can still be found: on error the UUID is returned too
// whenever the VM exists.
func (c *Client) CreateMachine(ctx context.Context, node string, m Machine) (string, error) {
	if m.ImageUUID != nil && *m.ImageUUID != "" {
		if err := c.EnsureImage(ctx, node, *m.ImageUUID); err != nil {
			return "", err
		}
	} else if m.Brand == "joyent" || m.Brand == "joyent-minimal" || m.Brand == "lx" {
		return "", fmt.Errorf("brand %q needs image_uuid", m.Brand)
	}
	// vmadm requires kernel_version for lx zones but does not take it from
	// the image, so do what Triton does: use the image's kernel_version tag.
	if m.Brand == "lx" && (m.KernelVersion == nil || *m.KernelVersion == "") {
		kv, err := c.imageKernelVersion(ctx, node, *m.ImageUUID)
		if err != nil {
			return "", err
		}
		m.KernelVersion = &kv
	}
	for _, d := range m.Disks {
		if d.ImageUUID != nil && *d.ImageUUID != "" {
			if err := c.EnsureImage(ctx, node, *d.ImageUUID); err != nil {
				return "", err
			}
		}
	}

	// vmadm can hand the same MAC to VMs created at the same moment, which
	// then fail with "MAC address is already in use": pick them here.
	for i := range m.NICs {
		if m.NICs[i].MAC == "" {
			mac, err := randomMAC()
			if err != nil {
				return "", err
			}
			m.NICs[i].MAC = mac
		}
	}

	// vmadm requires a model on every disk and NIC of an HVM. Default them
	// as Triton does: to the boot image's disk_driver and nic_driver, or
	// to virtio.
	if m.Brand == "bhyve" || m.Brand == "kvm" {
		diskModel, nicModel := "virtio", "virtio"
		if img := bootImage(m.Disks); img != "" {
			man, err := c.installedManifest(ctx, node, img)
			if err != nil {
				return "", err
			}
			if man.DiskDriver != "" {
				diskModel = man.DiskDriver
			}
			if man.NICDriver != "" {
				nicModel = man.NICDriver
			}
		}
		for i := range m.Disks {
			if m.Disks[i].Model == nil || *m.Disks[i].Model == "" {
				m.Disks[i].Model = &diskModel
			}
		}
		for i := range m.NICs {
			if m.NICs[i].Model == nil || *m.NICs[i].Model == "" {
				m.NICs[i].Model = &nicModel
			}
		}
	}

	if m.UUID == "" {
		m.UUID = uuid.NewString()
	}

	// vmadm drops the dns_domain of an HVM, so it is added to the zone with
	// zonecfg: create the VM without starting it, since cloud-init reads the
	// domain on first boot.
	var domain string
	start := false
	if (m.Brand == "bhyve" || m.Brand == "kvm") && m.DNSDomain != nil {
		domain, m.DNSDomain = *m.DNSDomain, nil
		if !ValidDomain(domain) {
			return "", fmt.Errorf("invalid dns_domain %q", domain)
		}
		if img := bootImage(m.Disks); img != "" {
			man, err := c.installedManifest(ctx, node, img)
			if err != nil {
				return "", err
			}
			if man.Tags[noCloudTag] == "nocloud" {
				return "", errNoCloudDomain
			}
		}
		start = m.Autoboot == nil || *m.Autoboot
		no := false
		m.Autoboot = &no
	}
	payload, err := json.Marshal(m)
	if err != nil {
		return "", err
	}
	if _, err := c.run(ctx, node, "vmadm create", payload); err != nil {
		if exists, _ := c.MachineExists(context.WithoutCancel(ctx), node, m.UUID); exists {
			return m.UUID, fmt.Errorf("vmadm create: %w", err)
		}
		return "", fmt.Errorf("vmadm create: %w", err)
	}
	if domain != "" {
		if err := c.setHVMDomain(ctx, node, m.UUID, domain, false); err != nil {
			return m.UUID, err
		}
	}
	if start {
		if _, err := c.run(ctx, node, "vmadm start "+m.UUID, nil); err != nil {
			return m.UUID, fmt.Errorf("vmadm start: %w", err)
		}
		yes := true
		if err := c.UpdateMachine(ctx, node, m.UUID, MachineUpdate{Autoboot: &yes}); err != nil {
			return m.UUID, err
		}
	}
	return m.UUID, nil
}

// noCloudTag is the image tag naming the cloud-init datasource.
const noCloudTag = "org.smartos:cloudinit_datasource"

var errNoCloudDomain = errors.New("dns_domain does not work with images for cloud-init's NoCloud datasource, such as this one: " +
	"SmartOS gives them a network configuration without a search domain. " +
	"Remove dns_domain, or set the search domain in customer_metadata[\"cloud-init:network-config\"]")

// setHVMDomain sets the dns-domain attribute of an HVM's zone, which vmadm
// reports as dns_domain and the metadata agent serves to the guest as
// sdc:dns_domain, although vmadm itself only sets it for zones. replace says
// the attribute exists already.
func (c *Client) setHVMDomain(ctx context.Context, node, id, domain string, replace bool) error {
	if !ValidUUID(id) {
		return fmt.Errorf("invalid VM UUID %q", id)
	}
	if !ValidDomain(domain) {
		return fmt.Errorf("invalid dns_domain %q", domain)
	}
	script := "add attr; set name=dns-domain; set type=string; "
	if replace {
		script = "select attr name=dns-domain; "
	}
	script += `set value="` + domain + `"; end`
	if _, err := c.run(ctx, node, "zonecfg -z "+id+" "+shellQuote(script), nil); err != nil {
		return fmt.Errorf("setting dns_domain: zonecfg: %w", err)
	}
	return nil
}

// randomMAC returns a random locally administered unicast MAC address, the
// kind vmadm generates.
func randomMAC() (string, error) {
	b := make([]byte, 6)
	if _, err := rand.Read(b); err != nil {
		return "", fmt.Errorf("generating a MAC address: %w", err)
	}
	b[0] = b[0]&^0x01 | 0x02
	return net.HardwareAddr(b).String(), nil
}

// MachineExists reports whether a VM with this UUID exists on the node.
func (c *Client) MachineExists(ctx context.Context, node, id string) (bool, error) {
	if !ValidUUID(id) {
		return false, fmt.Errorf("invalid VM UUID %q", id)
	}
	out, err := c.run(ctx, node, "vmadm list -p -o uuid uuid="+id, nil)
	if err != nil {
		return false, fmt.Errorf("vmadm list: %w", err)
	}
	return strings.TrimSpace(string(out)) == id, nil
}

// GetMachine returns the VM, or ErrNotFound.
func (c *Client) GetMachine(ctx context.Context, node, id string) (*Machine, error) {
	if !ValidUUID(id) {
		return nil, fmt.Errorf("invalid VM UUID %q", id)
	}
	out, err := c.run(ctx, node, "vmadm get "+id, nil)
	if err != nil {
		if exists, lerr := c.MachineExists(ctx, node, id); lerr == nil && !exists {
			return nil, ErrNotFound
		}
		return nil, fmt.Errorf("vmadm get: %w", err)
	}
	var m Machine
	if err := json.Unmarshal(out, &m); err != nil {
		return nil, fmt.Errorf("parsing vmadm get output: %w", err)
	}
	m.withoutNoCloudDisk()
	return &m, nil
}

// bootImage returns the image on the boot disk, or on the first disk with
// an image when none is marked boot.
func bootImage(disks []Disk) string {
	image := ""
	for _, d := range disks {
		if d.ImageUUID == nil || *d.ImageUUID == "" {
			continue
		}
		if d.Boot != nil && *d.Boot {
			return *d.ImageUUID
		}
		if image == "" {
			image = *d.ImageUUID
		}
	}
	return image
}

// UpdateMachine applies u to the VM. An empty update does nothing.
func (c *Client) UpdateMachine(ctx context.Context, node, id string, u MachineUpdate) error {
	if !ValidUUID(id) {
		return fmt.Errorf("invalid VM UUID %q", id)
	}
	if u.IsEmpty() {
		return nil
	}
	payload, err := json.Marshal(u)
	if err != nil {
		return err
	}
	if _, err := c.run(ctx, node, "vmadm update "+id, payload); err != nil {
		return fmt.Errorf("vmadm update: %w", err)
	}
	return nil
}

// RestartError reports that an update was saved but the VM could not be
// stopped, started or rebooted to apply it.
type RestartError struct {
	Op  string // stop, start or reboot
	Err error
}

func (e *RestartError) Error() string { return fmt.Sprintf("vmadm %s: %v", e.Op, e.Err) }
func (e *RestartError) Unwrap() error { return e.Err }

// ApplyUpdate applies u to the VM m, as GetMachine returned it, and restarts
// a running VM when the change only takes effect then. It reports whether
// the VM was restarted.
//
//   - Disk changes: vmadm accepts them only while the VM is stopped, so a
//     running VM is stopped (gracefully; vmadm halts it after 180 seconds),
//     updated and started again. Everything else is applied first, so that
//     a raised flexible_disk_size is in place before disks are added or
//     grown into it.
//   - NIC changes on any brand, and an HVM's memory, CPUs, bootrom,
//     bhyve_extra_opts and VNC: a running VM is rebooted.
//
// An HVM's dns_domain is set with zonecfg (see setHVMDomain).
//
// New NICs get a MAC, and on an HVM a model, as in CreateMachine; new HVM
// disks get a model.
func (c *Client) ApplyUpdate(ctx context.Context, node string, m *Machine, u MachineUpdate) (bool, error) {
	hvm := m.Brand == "bhyve" || m.Brand == "kvm"
	nicModel, diskModel := "virtio", "virtio"
	for _, n := range m.NICs {
		if n.Model != nil && *n.Model != "" {
			nicModel = *n.Model
			break
		}
	}
	for _, d := range m.Disks {
		if d.Model != nil && *d.Model != "" {
			diskModel = *d.Model
			break
		}
	}
	for i := range u.AddNICs {
		if u.AddNICs[i].MAC == "" {
			mac, err := randomMAC()
			if err != nil {
				return false, err
			}
			u.AddNICs[i].MAC = mac
		}
		if hvm && (u.AddNICs[i].Model == nil || *u.AddNICs[i].Model == "") {
			u.AddNICs[i].Model = &nicModel
		}
	}
	for i := range u.AddDisks {
		if u.AddDisks[i].Model == nil || *u.AddDisks[i].Model == "" {
			u.AddDisks[i].Model = &diskModel
		}
		if img := u.AddDisks[i].ImageUUID; img != nil && *img != "" {
			if err := c.EnsureImage(ctx, node, *img); err != nil {
				return false, err
			}
		}
	}

	if hvm && u.DNSDomain != nil {
		if path, _ := m.InternalMetadata[NoCloudPathKey].(string); path != "" {
			return false, errNoCloudDomain
		}
		if err := c.setHVMDomain(ctx, node, m.UUID, *u.DNSDomain, m.DNSDomain != nil); err != nil {
			return false, err
		}
		u.DNSDomain = nil
	}

	if !u.ChangesDisks() {
		if err := c.UpdateMachine(ctx, node, m.UUID, u); err != nil {
			return false, err
		}
		if !u.NeedsReboot(hvm) {
			return false, nil
		}
		rebooted, err := c.RebootMachine(ctx, node, m.UUID)
		if err != nil {
			return false, &RestartError{Op: "reboot", Err: err}
		}
		return rebooted, nil
	}

	disks := MachineUpdate{AddDisks: u.AddDisks, UpdateDisks: u.UpdateDisks, RemoveDisks: u.RemoveDisks}
	u.AddDisks, u.UpdateDisks, u.RemoveDisks = nil, nil, nil
	running := m.State == "running"
	if running {
		if _, err := c.run(ctx, node, "vmadm stop "+m.UUID, nil); err != nil {
			return false, fmt.Errorf("stopping the VM to change its disks: vmadm stop: %w", err)
		}
	}
	err := c.UpdateMachine(ctx, node, m.UUID, u)
	if err == nil {
		err = c.UpdateMachine(ctx, node, m.UUID, disks)
	}
	if running {
		// Start it again even when the update failed, as it was before.
		if _, serr := c.run(context.WithoutCancel(ctx), node, "vmadm start "+m.UUID, nil); serr != nil {
			if err != nil {
				return false, fmt.Errorf("%w; then starting the VM again failed too: vmadm start: %v", err, serr)
			}
			return false, &RestartError{Op: "start", Err: serr}
		}
	}
	return running && err == nil, err
}

// RebootMachine reboots the VM if it is running, and reports whether it
// did. vmadm refuses to reboot a VM in any other state; a stopped VM picks
// up its new configuration when it next starts anyway. vmadm reboot returns
// once the VM is running again. A VM that vmadm fails to reboot without it
// having restarted is stopped and started instead.
func (c *Client) RebootMachine(ctx context.Context, node, id string) (bool, error) {
	m, err := c.GetMachine(ctx, node, id)
	if err != nil {
		return false, err
	}
	if m.State != "running" {
		return false, nil
	}
	_, err = c.run(ctx, node, "vmadm reboot "+id, nil)
	if err == nil {
		return true, nil
	}
	// vmadm reboots a zone by running its reboot command, which some lx
	// images (Void Linux) ignore: vmadm then times out with the zone never
	// restarted. Stop it instead (vmadm halts a zone that does not shut
	// down within 60 seconds) and start it again.
	after, gerr := c.GetMachine(ctx, node, id)
	if gerr != nil || after.State != "running" || after.BootTimestamp != m.BootTimestamp {
		return false, fmt.Errorf("vmadm reboot: %w", err)
	}
	if _, serr := c.run(ctx, node, "vmadm stop "+id, nil); serr != nil {
		return false, fmt.Errorf("vmadm reboot: %w; then vmadm stop: %v", err, serr)
	}
	if _, serr := c.run(ctx, node, "vmadm start "+id, nil); serr != nil {
		return false, fmt.Errorf("vmadm reboot: %w; then vmadm start: %v", err, serr)
	}
	return true, nil
}

// DeleteMachine deletes the VM. A VM that is already gone is not an error.
func (c *Client) DeleteMachine(ctx context.Context, node, id string) error {
	if !ValidUUID(id) {
		return fmt.Errorf("invalid VM UUID %q", id)
	}
	if _, err := c.run(ctx, node, "vmadm delete "+id, nil); err != nil {
		if exists, lerr := c.MachineExists(ctx, node, id); lerr == nil && !exists {
			return nil
		}
		return fmt.Errorf("vmadm delete: %w", err)
	}
	return nil
}

// EnsureImage imports the image unless it is already installed.
func (c *Client) EnsureImage(ctx context.Context, node, id string) error {
	if !ValidUUID(id) {
		return fmt.Errorf("invalid image UUID %q", id)
	}
	if _, err := c.run(ctx, node, "imgadm get "+id, nil); err == nil {
		return nil
	}
	if _, err := c.run(ctx, node, "imgadm import -q "+id, nil); err != nil {
		return fmt.Errorf("importing image %s: %w", id, err)
	}
	return nil
}

// manifest is the part of an image manifest the provider uses.
type manifest struct {
	Tags       map[string]any `json:"tags"`
	DiskDriver string         `json:"disk_driver"`
	NICDriver  string         `json:"nic_driver"`
}

// installedManifest returns the manifest of an image installed on the node.
func (c *Client) installedManifest(ctx context.Context, node, id string) (*manifest, error) {
	out, err := c.run(ctx, node, "imgadm get "+id, nil)
	if err != nil {
		return nil, fmt.Errorf("imgadm get: %w", err)
	}
	var img struct {
		Manifest manifest `json:"manifest"`
	}
	if err := json.Unmarshal(out, &img); err != nil {
		return nil, fmt.Errorf("parsing imgadm get output: %w", err)
	}
	return &img.Manifest, nil
}

// imageKernelVersion returns the kernel_version tag of an installed image.
func (c *Client) imageKernelVersion(ctx context.Context, node, id string) (string, error) {
	man, err := c.installedManifest(ctx, node, id)
	if err != nil {
		return "", err
	}
	kv, _ := man.Tags["kernel_version"].(string)
	if kv == "" {
		return "", fmt.Errorf("image %s has no kernel_version tag: set kernel_version for this lx zone", id)
	}
	return kv, nil
}

// FindImage looks up an image, first among installed images and then among
// those the node's image sources offer. For an exact version it stops at the
// first that has it; for the most recent it compares both by published_at,
// preferring the installed copy of the same image. It returns ErrNotFound
// when neither has a match, and an error when the matches are of more than
// one type and q.Type is unset. It does not import the image.
func (c *Client) FindImage(ctx context.Context, node string, q ImageQuery) (*Image, error) {
	filter := shellQuote("name=" + q.Name)
	if !q.MostRecent {
		filter += " " + shellQuote("version="+q.Version)
	}
	if q.Type != "" {
		filter += " " + shellQuote("type="+q.Type)
	}
	var found []Image
	for _, cmd := range []string{"imgadm list -j ", "imgadm avail -j "} {
		out, err := c.run(ctx, node, cmd+filter, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
		}
		imgs, err := parseImages(out)
		if err != nil {
			return nil, fmt.Errorf("parsing %s output: %w", strings.TrimSpace(cmd), err)
		}
		found = append(found, imgs...)
		if !q.MostRecent && len(found) > 0 {
			break
		}
	}
	if len(found) == 0 {
		return nil, ErrNotFound
	}
	if q.Type == "" {
		var types []string
		for _, img := range found {
			if !slices.Contains(types, img.Type) {
				types = append(types, img.Type)
			}
		}
		if len(types) > 1 {
			slices.Sort(types)
			return nil, fmt.Errorf("images named %s are of several types (%s): set type to choose one", q.Name, strings.Join(types, ", "))
		}
	}
	best := found[0]
	if q.MostRecent {
		for _, img := range found[1:] {
			if publishedAt(img).After(publishedAt(best)) {
				best = img
			}
		}
	}
	return &best, nil
}

// publishedAt parses an image's published_at; unset or invalid is the zero time.
func publishedAt(img Image) time.Time {
	t, _ := time.Parse(time.RFC3339Nano, img.PublishedAt)
	return t
}

func parseImages(out []byte) ([]Image, error) {
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return nil, nil
	}
	var entries []struct {
		Manifest struct {
			UUID        string `json:"uuid"`
			Name        string `json:"name"`
			Version     string `json:"version"`
			Type        string `json:"type"`
			PublishedAt string `json:"published_at"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, err
	}
	imgs := make([]Image, 0, len(entries))
	for _, e := range entries {
		m := e.Manifest
		imgs = append(imgs, Image{UUID: m.UUID, Name: m.Name, Version: m.Version, Type: m.Type, PublishedAt: m.PublishedAt})
	}
	return imgs, nil
}
