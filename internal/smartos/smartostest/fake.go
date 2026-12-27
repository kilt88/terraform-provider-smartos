// Package smartostest provides an in-memory stand-in for the vmadm and imgadm
// commands of SmartOS nodes, for tests that cannot reach a real host.
package smartostest

import (
	"context"
	"encoding/json"
	"fmt"
	"regexp"
	"strings"
	"sync"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

// Image is an image a fake node can list or import.
type Image struct {
	UUID, Name, Version string
	// Type is the manifest's type (zone-dataset, lx-dataset, zvol), and
	// PublishedAt its published_at.
	Type, PublishedAt string
	// KernelVersion is the kernel_version tag of an lx image.
	KernelVersion string
	// DiskDriver and NICDriver are an HVM image's disk_driver and nic_driver.
	DiskDriver, NICDriver string
	// Bootrom is the image's requirements.bootrom.
	Bootrom string
	// NoCloud tags the image for cloud-init's NoCloud datasource, for which
	// vmadm adds a CIDATA disk to the VM.
	NoCloud bool
}

func (img Image) manifest() map[string]any {
	tags := map[string]any{}
	if img.KernelVersion != "" {
		tags["kernel_version"] = img.KernelVersion
	}
	if img.NoCloud {
		tags["org.smartos:cloudinit_datasource"] = "nocloud"
	}
	m := map[string]any{"uuid": img.UUID, "name": img.Name, "version": img.Version, "tags": tags}
	if img.Type != "" {
		m["type"] = img.Type
	}
	if img.PublishedAt != "" {
		m["published_at"] = img.PublishedAt
	}
	if img.DiskDriver != "" {
		m["disk_driver"] = img.DiskDriver
	}
	if img.NICDriver != "" {
		m["nic_driver"] = img.NICDriver
	}
	if img.Bootrom != "" {
		m["requirements"] = map[string]any{"bootrom": img.Bootrom}
	}
	return m
}

// Node is the state of one fake SmartOS node.
type Node struct {
	VMs       map[string]map[string]any
	Installed map[string]Image
	Available map[string]Image
	// Sysinfo is what sysinfo(8) prints. New nodes look like bare metal.
	Sysinfo map[string]any
}

// Runner implements smartos.Runner against in-memory nodes.
type Runner struct {
	mu       sync.Mutex
	Nodes    map[string]*Node
	Commands []string
	// Fail makes the next command starting with this prefix exit 1.
	Fail map[string]string
	// Reboots counts `vmadm reboot` per VM, Stops `vmadm stop`.
	Reboots map[string]int
	Stops   map[string]int
}

// New returns a Runner with empty nodes of the given names.
func New(nodes ...string) *Runner {
	r := &Runner{Nodes: map[string]*Node{}, Fail: map[string]string{}, Reboots: map[string]int{}, Stops: map[string]int{}}
	for _, n := range nodes {
		r.Nodes[n] = &Node{VMs: map[string]map[string]any{}, Installed: map[string]Image{}, Available: map[string]Image{},
			Sysinfo: map[string]any{"Manufacturer": "Supermicro", "Product": "Super Server"}}
	}
	return r
}

// AddAvailableImage makes an image importable on a node.
func (r *Runner) AddAvailableImage(node string, img Image) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Nodes[node].Available[img.UUID] = img
}

// VM returns a copy of a VM's properties, or nil.
func (r *Runner) VM(node, id string) map[string]any {
	r.mu.Lock()
	defer r.mu.Unlock()
	vm := r.Nodes[node].VMs[id]
	if vm == nil {
		return nil
	}
	b, _ := json.Marshal(vm)
	var out map[string]any
	_ = json.Unmarshal(b, &out)
	return out
}

// SetVM replaces properties of a VM, as a change made outside Terraform.
func (r *Runner) SetVM(node, id string, props map[string]any) {
	r.mu.Lock()
	defer r.mu.Unlock()
	for k, v := range props {
		if v == nil {
			delete(r.Nodes[node].VMs[id], k)
		} else {
			r.Nodes[node].VMs[id][k] = v
		}
	}
}

// DeleteVM removes a VM, as a deletion made outside Terraform.
func (r *Runner) DeleteVM(node, id string) {
	r.mu.Lock()
	defer r.mu.Unlock()
	delete(r.Nodes[node].VMs, id)
}

func fail(cmd, msg string) ([]byte, []byte, error) {
	return nil, []byte(msg), &smartos.ExitError{Command: cmd, Status: 1, Stderr: msg}
}

// Run implements smartos.Runner.
func (r *Runner) Run(_ context.Context, nodeName, cmd string, stdin []byte) ([]byte, []byte, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.Commands = append(r.Commands, nodeName+": "+cmd)

	for prefix, msg := range r.Fail {
		if strings.HasPrefix(cmd, prefix) {
			delete(r.Fail, prefix)
			return fail(cmd, msg)
		}
	}

	node := r.Nodes[nodeName]
	if node == nil {
		return nil, nil, fmt.Errorf("fake: unknown node %q", nodeName)
	}
	args := splitArgs(cmd)
	if len(args) == 1 && args[0] == "sysinfo" {
		out, _ := json.Marshal(node.Sysinfo)
		return out, nil, nil
	}
	if len(args) < 2 {
		return fail(cmd, "fake: unsupported command")
	}
	if args[0] == "zonecfg" {
		return zonecfg(node, cmd)
	}

	switch args[0] + " " + args[1] {
	case "vmadm create":
		return r.create(node, cmd, stdin)
	case "vmadm get":
		vm := node.VMs[args[2]]
		if vm == nil {
			return fail(cmd, "Unable to find VM "+args[2])
		}
		out, _ := json.Marshal(vm)
		return out, nil, nil
	case "vmadm update":
		vm := node.VMs[args[2]]
		if vm == nil {
			return fail(cmd, "Unable to find VM "+args[2])
		}
		return update(node, args[2], vm, cmd, stdin)
	case "vmadm stop", "vmadm start":
		vm := node.VMs[args[2]]
		if vm == nil {
			return fail(cmd, "Unable to find VM "+args[2])
		}
		want := map[string]string{"stop": "stopped", "start": "running"}[args[1]]
		if vm["state"] == want {
			return fail(cmd, fmt.Sprintf("VM is already %q", want))
		}
		vm["state"] = want
		r.Stops[args[2]] += map[string]int{"stop": 1}[args[1]]
		return nil, []byte("Successfully completed " + args[1] + " for VM " + args[2] + "\n"), nil
	case "vmadm reboot":
		vm := node.VMs[args[2]]
		if vm == nil {
			return fail(cmd, "Unable to find VM "+args[2])
		}
		if vm["state"] != "running" {
			return fail(cmd, fmt.Sprintf("Cannot reboot vm from state %q, must be \"running\"", vm["state"]))
		}
		r.Reboots[args[2]]++
		return nil, []byte("Successfully completed reboot for VM " + args[2] + "\n"), nil
	case "vmadm delete":
		if node.VMs[args[2]] == nil {
			return fail(cmd, "Unable to find VM "+args[2])
		}
		delete(node.VMs, args[2])
		return nil, []byte("Successfully deleted VM " + args[2] + "\n"), nil
	case "vmadm list":
		id := strings.TrimPrefix(args[len(args)-1], "uuid=")
		if node.VMs[id] != nil {
			return []byte(id + "\n"), nil, nil
		}
		return nil, nil, nil
	case "imgadm get":
		if img, ok := node.Installed[args[2]]; ok {
			out, _ := json.Marshal(map[string]any{"manifest": img.manifest()})
			return out, nil, nil
		}
		return fail(cmd, "imgadm get: error: image "+args[2]+" was not found")
	case "imgadm show":
		img, ok := node.Installed[args[2]]
		if !ok {
			img, ok = node.Available[args[2]]
		}
		if !ok {
			return fail(cmd, "imgadm show: error (ImageNotFound): image \""+args[2]+"\" was not found")
		}
		out, _ := json.Marshal(img.manifest())
		return out, nil, nil
	case "imgadm import":
		id := args[len(args)-1]
		img, ok := node.Available[id]
		if !ok {
			return fail(cmd, "imgadm import: error: image "+id+" not found in any source")
		}
		node.Installed[id] = img
		return nil, nil, nil
	case "imgadm list":
		return listImages(node.Installed, args[3:])
	case "imgadm avail":
		return listImages(node.Available, args[3:])
	}
	return fail(cmd, "fake: unsupported command")
}

func (r *Runner) create(node *Node, cmd string, stdin []byte) ([]byte, []byte, error) {
	var vm map[string]any
	if err := json.Unmarshal(stdin, &vm); err != nil {
		return fail(cmd, "invalid JSON payload: "+err.Error())
	}
	id, _ := vm["uuid"].(string)
	if id == "" {
		return fail(cmd, "fake: payload has no uuid")
	}
	if img, ok := vm["image_uuid"].(string); ok {
		if _, installed := node.Installed[img]; !installed {
			return fail(cmd, "image "+img+" is not installed")
		}
	}
	// Like vmadm: lx zones need kernel_version, and their netN become ethN.
	if vm["brand"] == "lx" {
		if kv, _ := vm["kernel_version"].(string); kv == "" {
			return fail(cmd, `{"bad_values":[],"bad_properties":[],"missing_properties":["kernel_version"]}`)
		}
		nics, _ := vm["nics"].([]any)
		for _, n := range nics {
			nic := n.(map[string]any)
			if name, _ := nic["interface"].(string); strings.HasPrefix(name, "net") {
				nic["interface"] = "eth" + strings.TrimPrefix(name, "net")
			}
		}
	}
	if vm["brand"] == "bhyve" || vm["brand"] == "kvm" {
		nics, _ := vm["nics"].([]any)
		for _, n := range nics {
			if _, ok := n.(map[string]any)["model"]; !ok {
				return fail(cmd, "missing .model option for NIC")
			}
		}
		for _, d := range asList(vm["disks"]) {
			if _, ok := d.(map[string]any)["model"]; !ok {
				out, _ := json.Marshal(d)
				return fail(cmd, "missing .model option for disk:\n"+string(out))
			}
		}
	}
	setDefault(vm, "autoboot", true)
	setDefault(vm, "customer_metadata", map[string]any{})
	// Like vmadm: dns_domain is local by default, and dropped on an HVM.
	if vm["brand"] == "bhyve" || vm["brand"] == "kvm" {
		delete(vm, "dns_domain")
	} else {
		setDefault(vm, "dns_domain", "local")
	}
	setDefault(vm, "quota", 10.0)
	hvm := vm["brand"] == "bhyve" || vm["brand"] == "kvm"
	vm["state"] = "running"
	if hvm && vm["autoboot"] == false {
		vm["state"] = "stopped"
	}
	if mem, ok := vm["ram"].(float64); ok {
		if hvm {
			setDefault(vm, "max_physical_memory", mem+hvmOverhead)
		} else {
			setDefault(vm, "max_physical_memory", mem)
		}
	}
	clearDefaults(vm)
	setDefault(vm, "max_physical_memory", 256.0)

	nics, _ := vm["nics"].([]any)
	hasPrimary := false
	for _, n := range nics {
		if p, _ := n.(map[string]any)["primary"].(bool); p {
			hasPrimary = true
		}
	}
	for i, n := range nics {
		nic := n.(map[string]any)
		setIP(nic)
		setDefault(nic, "mac", fmt.Sprintf("90:b8:d0:00:00:%02x", i))
		if i == 0 && !hasPrimary {
			nic["primary"] = true
		}
	}
	disks, _ := vm["disks"].([]any)
	var bootImage *Image
	for i, d := range disks {
		disk := d.(map[string]any)
		setDefault(disk, "boot", false)
		setDefault(disk, "compression", "off")
		disk["path"] = fmt.Sprintf("/dev/zvol/rdsk/zones/%s/disk%d", id, i)
		if img, ok := disk["image_uuid"].(string); ok {
			inst, installed := node.Installed[img]
			if !installed {
				return fail(cmd, "image "+img+" is not installed")
			}
			if bootImage == nil || disk["boot"] == true {
				bootImage = &inst
			}
			setDefault(disk, "image_size", 10240.0)
			setDefault(disk, "size", disk["image_size"])
		}
	}
	// Like vmadm: the boot image's required bootrom applies when none is
	// given, and a NoCloud image gets a CIDATA disk recorded in
	// internal_metadata, with the quota raised to hold it.
	if bootImage != nil {
		if bootImage.Bootrom != "" {
			setDefault(vm, "bootrom", bootImage.Bootrom)
		}
		if bootImage.NoCloud {
			path := fmt.Sprintf("/dev/zvol/rdsk/zones/%s/disk%d", id, len(disks))
			vm["disks"] = append(disks, map[string]any{
				"path": path, "size": 16.0, "block_size": 512.0, "boot": false,
				"model": "virtio", "media": "disk", "compression": "off",
			})
			vm["internal_metadata"] = map[string]any{smartos.NoCloudPathKey: path}
			if fds, ok := vm["flexible_disk_size"].(float64); ok {
				vm["flexible_disk_size"] = fds + 16
			}
			if q, _ := vm["quota"].(float64); q < 1 {
				vm["quota"] = q + 1
			}
		}
	}

	// Like the VNIC layer: a MAC in use by another VM is refused.
	for otherID, other := range node.VMs {
		for _, on := range asList(other["nics"]) {
			for _, n := range nics {
				if on.(map[string]any)["mac"] == n.(map[string]any)["mac"] {
					return fail(cmd, "dladm: vnic creation failed: MAC address is already in use (by "+otherID+")")
				}
			}
		}
	}

	node.VMs[id] = vm
	return nil, []byte("Successfully created VM " + id + "\n"), nil
}

var zonecfgDomain = regexp.MustCompile(`^zonecfg -z (\S+) '(add attr; set name=dns-domain; set type=string|select attr name=dns-domain); set value="([^"]*)"; end'$`)

// zonecfg adds or changes the dns-domain attribute, and nothing else.
func zonecfg(node *Node, cmd string) ([]byte, []byte, error) {
	m := zonecfgDomain.FindStringSubmatch(cmd)
	if m == nil {
		return fail(cmd, "fake: unsupported zonecfg command")
	}
	vm := node.VMs[m[1]]
	if vm == nil {
		return fail(cmd, m[1]+": No such zone configured")
	}
	if _, has := vm["dns_domain"]; has == strings.HasPrefix(m[2], "add") {
		return fail(cmd, "fake: attr dns-domain exists already, or does not exist")
	}
	vm["dns_domain"] = m[3]
	return nil, nil, nil
}

func update(node *Node, id string, vm map[string]any, cmd string, stdin []byte) ([]byte, []byte, error) {
	var u map[string]any
	if err := json.Unmarshal(stdin, &u); err != nil {
		return fail(cmd, "invalid JSON payload: "+err.Error())
	}
	if msg := updateNICs(node, vm, u); msg != "" {
		return fail(cmd, msg)
	}
	if msg := updateDisks(id, vm, u); msg != "" {
		return fail(cmd, msg)
	}
	md, _ := vm["customer_metadata"].(map[string]any)
	if md == nil {
		md = map[string]any{}
		vm["customer_metadata"] = md
	}
	for k, v := range u {
		switch k {
		case "set_customer_metadata":
			for mk, mv := range v.(map[string]any) {
				md[mk] = mv
			}
		case "remove_customer_metadata":
			for _, mk := range v.([]any) {
				delete(md, mk.(string))
			}
		case "add_nics", "update_nics", "remove_nics", "add_disks", "update_disks", "remove_disks":
		case "dns_domain":
			// Like vmadm: ignored on an HVM.
			if vm["brand"] != "bhyve" && vm["brand"] != "kvm" {
				vm[k] = v
			}
		default:
			vm[k] = v
		}
	}
	// Like vmadm: an HVM's memory limit follows its ram.
	if mem, ok := u["ram"].(float64); ok {
		if vm["brand"] == "bhyve" || vm["brand"] == "kvm" {
			vm["max_physical_memory"] = mem + hvmOverhead
		} else {
			vm["max_physical_memory"] = mem
		}
	}
	clearDefaults(vm)
	return nil, []byte("Successfully updated VM\n"), nil
}

// updateNICs applies add_nics, update_nics and remove_nics as vmadm does:
// NICs are picked by MAC, an lx zone's netN becomes ethN, an HVM NIC needs a
// model, and the primary flag stays on exactly one NIC. It returns vmadm's
// error message, or "".
func updateNICs(node *Node, vm map[string]any, u map[string]any) string {
	nics := asList(vm["nics"])
	byMAC := func(mac any) map[string]any {
		for _, n := range nics {
			if n.(map[string]any)["mac"] == mac {
				return n.(map[string]any)
			}
		}
		return nil
	}
	setPrimary := func(nic map[string]any) {
		for _, n := range nics {
			delete(n.(map[string]any), "primary")
		}
		nic["primary"] = true
	}
	for _, a := range asList(u["add_nics"]) {
		nic := a.(map[string]any)
		if nic["mac"] == nil {
			return "fake: add_nics without mac"
		}
		if byMAC(nic["mac"]) != nil {
			return fmt.Sprintf("Cannot add multiple NICs with the same MAC: %s", nic["mac"])
		}
		for _, other := range node.VMs {
			for _, on := range asList(other["nics"]) {
				if on.(map[string]any)["mac"] == nic["mac"] {
					return "dladm: vnic creation failed: MAC address is already in use"
				}
			}
		}
		if (vm["brand"] == "bhyve" || vm["brand"] == "kvm") && nic["model"] == nil {
			return "missing .model option for NIC"
		}
		if name, _ := nic["interface"].(string); vm["brand"] == "lx" && strings.HasPrefix(name, "net") {
			nic["interface"] = "eth" + strings.TrimPrefix(name, "net")
		}
		setIP(nic)
		nics = append(nics, nic)
		if nic["primary"] == true {
			setPrimary(nic)
		}
	}
	for _, a := range asList(u["update_nics"]) {
		upd := a.(map[string]any)
		nic := byMAC(upd["mac"])
		if nic == nil {
			return fmt.Sprintf("Cannot update NIC %s: not found", upd["mac"])
		}
		for k, v := range upd {
			nic[k] = v
		}
		setIP(nic)
		if upd["primary"] == true {
			setPrimary(nic)
		}
	}
	for _, mac := range asList(u["remove_nics"]) {
		kept := nics[:0]
		for _, n := range nics {
			if n.(map[string]any)["mac"] != mac {
				kept = append(kept, n)
			}
		}
		nics = kept
	}
	if len(nics) > 0 {
		hasPrimary := false
		for _, n := range nics {
			if n.(map[string]any)["primary"] == true {
				hasPrimary = true
			}
		}
		if !hasPrimary {
			nics[0].(map[string]any)["primary"] = true
		}
	}
	if _, ok := vm["nics"]; ok || len(nics) > 0 {
		vm["nics"] = nics
	}
	return ""
}

func setIP(nic map[string]any) {
	if ips, ok := nic["ips"].([]any); ok && len(ips) > 0 {
		ip, _, _ := strings.Cut(ips[0].(string), "/")
		nic["ip"] = ip
	}
}

// updateDisks applies add_disks, update_disks and remove_disks as vmadm does:
// only while the VM is stopped, picking disks by path, refusing to shrink, and
// only within flexible_disk_size (without it there is no room for more). It
// returns vmadm's error message, or "".
func updateDisks(id string, vm map[string]any, u map[string]any) string {
	adds, upds, rems := asList(u["add_disks"]), asList(u["update_disks"]), asList(u["remove_disks"])
	if len(adds)+len(upds)+len(rems) == 0 {
		return ""
	}
	if vm["state"] != "stopped" {
		return fmt.Sprintf("updates to disks are only allowed when state is \"stopped\", currently: %s", vm["state"])
	}
	// Work on a copy, so that a refused update changes nothing.
	var disks []any
	b, _ := json.Marshal(vm["disks"])
	_ = json.Unmarshal(b, &disks)
	total := func() float64 {
		t := 0.0
		for _, d := range disks {
			sz, _ := d.(map[string]any)["size"].(float64)
			t += sz
		}
		return t
	}
	fds, hasFDS := vm["flexible_disk_size"].(float64)
	for _, r := range rems {
		kept := disks[:0]
		for _, d := range disks {
			if d.(map[string]any)["path"] != r {
				kept = append(kept, d)
			}
		}
		disks = kept
	}
	for _, a := range upds {
		upd := a.(map[string]any)
		var disk map[string]any
		for _, d := range disks {
			if d.(map[string]any)["path"] == upd["path"] {
				disk = d.(map[string]any)
			}
		}
		if disk == nil {
			return fmt.Sprintf("Cannot update disk %s: not found", upd["path"])
		}
		if sz, ok := upd["size"].(float64); ok {
			if cur, _ := disk["size"].(float64); sz < cur {
				return fmt.Sprintf("cannot resize disk: new size must be greater than current size. (%v > %v)", cur, sz)
			}
		}
		for k, v := range upd {
			disk[k] = v
		}
	}
	next := len(asList(vm["disks"]))
	for _, a := range adds {
		disk := a.(map[string]any)
		if disk["model"] == nil {
			out, _ := json.Marshal(disk)
			return "missing .model option for disk:\n" + string(out)
		}
		setDefault(disk, "boot", false)
		setDefault(disk, "compression", "off")
		if _, ok := disk["image_uuid"]; ok {
			setDefault(disk, "image_size", 10240.0)
			setDefault(disk, "size", disk["image_size"])
		}
		disk["path"] = fmt.Sprintf("/dev/zvol/rdsk/zones/%s/disk%d", id, next)
		next++
		disks = append(disks, disk)
	}
	grows := len(adds) > 0
	for _, a := range upds {
		if _, ok := a.(map[string]any)["size"]; ok {
			grows = true
		}
	}
	if grows && (!hasFDS || total() > fds) {
		return fmt.Sprintf("first of 1 error: Command failed: cannot create 'zones/%s/disk%d': out of space", id, next-1)
	}
	vm["disks"] = disks
	return ""
}

func listImages(images map[string]Image, filters []string) ([]byte, []byte, error) {
	want := map[string]string{}
	for _, f := range filters {
		k, v, _ := strings.Cut(f, "=")
		want[k] = v
	}
	out := []map[string]any{}
	for _, img := range images {
		if (want["name"] == "" || want["name"] == img.Name) && (want["version"] == "" || want["version"] == img.Version) &&
			(want["type"] == "" || want["type"] == img.Type) {
			out = append(out, map[string]any{"manifest": img.manifest()})
		}
	}
	b, _ := json.Marshal(out)
	return b, nil, nil
}

// hvmOverhead is what vmadm adds to an HVM's ram for max_physical_memory.
const hvmOverhead = 1280

// clearDefaults drops properties set to the value meaning "unset", which
// vmadm leaves out of `vmadm get`: "" and 0. (bootrom set to bios stays.)
func clearDefaults(vm map[string]any) {
	for _, k := range []string{"bhyve_extra_opts", "vnc_password"} {
		if vm[k] == "" {
			delete(vm, k)
		}
	}
	for _, k := range []string{"flexible_disk_size", "vnc_port"} {
		if vm[k] == 0.0 {
			delete(vm, k)
		}
	}
}

func asList(v any) []any {
	l, _ := v.([]any)
	return l
}

func setDefault(m map[string]any, k string, v any) {
	if _, ok := m[k]; !ok {
		m[k] = v
	}
}

// splitArgs splits a command line, honouring the single quotes the client
// uses (including its '"'"' escape for a quote inside a quoted string).
func splitArgs(cmd string) []string {
	var args []string
	var cur strings.Builder
	inArg, single, double := false, false, false
	for _, ch := range cmd {
		switch {
		case single:
			if ch == '\'' {
				single = false
			} else {
				cur.WriteRune(ch)
			}
		case double:
			if ch == '"' {
				double = false
			} else {
				cur.WriteRune(ch)
			}
		case ch == '\'':
			single, inArg = true, true
		case ch == '"':
			double, inArg = true, true
		case ch == ' ':
			if inArg {
				args = append(args, cur.String())
				cur.Reset()
				inArg = false
			}
		default:
			cur.WriteRune(ch)
			inArg = true
		}
	}
	if inArg {
		args = append(args, cur.String())
	}
	return args
}
