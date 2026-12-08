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
	"strings"
	"sync"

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
}

var uuidPattern = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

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
	return m.UUID, nil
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

// RebootMachine reboots the VM if it is running, and reports whether it
// did. vmadm refuses to reboot a VM in any other state; a stopped VM picks
// up its new configuration when it next starts anyway. vmadm reboot returns
// once the VM is running again.
func (c *Client) RebootMachine(ctx context.Context, node, id string) (bool, error) {
	m, err := c.GetMachine(ctx, node, id)
	if err != nil {
		return false, err
	}
	if m.State != "running" {
		return false, nil
	}
	if _, err := c.run(ctx, node, "vmadm reboot "+id, nil); err != nil {
		return false, fmt.Errorf("vmadm reboot: %w", err)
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

// FindImage looks up an image by name and version, first among installed
// images and then among those the node's image sources offer. It returns
// ErrNotFound when neither has it. It does not import the image.
func (c *Client) FindImage(ctx context.Context, node, name, version string) (*Image, error) {
	filter := shellQuote("name="+name) + " " + shellQuote("version="+version)
	for _, cmd := range []string{"imgadm list -j ", "imgadm avail -j "} {
		out, err := c.run(ctx, node, cmd+filter, nil)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", strings.TrimSpace(cmd), err)
		}
		img, err := firstImage(out)
		if err != nil {
			return nil, fmt.Errorf("parsing %s output: %w", strings.TrimSpace(cmd), err)
		}
		if img != nil {
			return img, nil
		}
	}
	return nil, ErrNotFound
}

func firstImage(out []byte) (*Image, error) {
	out = bytes.TrimSpace(out)
	if len(out) == 0 {
		return nil, nil
	}
	var entries []struct {
		Manifest struct {
			UUID    string `json:"uuid"`
			Name    string `json:"name"`
			Version string `json:"version"`
		} `json:"manifest"`
	}
	if err := json.Unmarshal(out, &entries); err != nil {
		return nil, err
	}
	if len(entries) == 0 {
		return nil, nil
	}
	m := entries[0].Manifest
	return &Image{UUID: m.UUID, Name: m.Name, Version: m.Version}, nil
}
