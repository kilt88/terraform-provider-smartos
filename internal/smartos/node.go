package smartos

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
)

// NodeInfo is the part of sysinfo(8) the provider looks at.
type NodeInfo struct {
	Manufacturer string `json:"Manufacturer"`
	Product      string `json:"Product"`
}

// hypervisors maps a lower-case substring of a node's SMBIOS manufacturer
// or product to the hypervisor it identifies.
var hypervisors = []struct{ match, name string }{
	{"qemu", "QEMU/KVM"},
	{"kvm", "QEMU/KVM"},
	{"openstack", "OpenStack"},
	{"vmware", "VMware"},
	{"virtualbox", "VirtualBox"},
	{"innotek", "VirtualBox"},
	{"xen", "Xen"},
	{"bhyve", "bhyve"},
	{"parallels", "Parallels"},
	{"google compute engine", "Google Compute Engine"},
	{"microsoft corporation virtual machine", "Hyper-V"},
}

// Hypervisor returns the hypervisor the node itself runs under, or "" when
// it looks like bare metal. HVMs on such a node run nested.
func (n NodeInfo) Hypervisor() string {
	id := strings.ToLower(n.Manufacturer + " " + n.Product)
	for _, h := range hypervisors {
		if strings.Contains(id, h.match) {
			return h.name
		}
	}
	return ""
}

// NodeInfo returns the node's sysinfo, read once per node and then cached.
func (c *Client) NodeInfo(ctx context.Context, node string) (NodeInfo, error) {
	c.mu.Lock()
	info, ok := c.nodeInfo[node]
	c.mu.Unlock()
	if ok {
		return info, nil
	}
	out, err := c.run(ctx, node, "sysinfo", nil)
	if err != nil {
		return NodeInfo{}, fmt.Errorf("sysinfo: %w", err)
	}
	if err := json.Unmarshal(out, &info); err != nil {
		return NodeInfo{}, fmt.Errorf("parsing sysinfo output: %w", err)
	}
	c.mu.Lock()
	if c.nodeInfo == nil {
		c.nodeInfo = map[string]NodeInfo{}
	}
	c.nodeInfo[node] = info
	c.mu.Unlock()
	return info, nil
}

// ImageName returns the name of an image installed on the node or offered
// by its image sources.
func (c *Client) ImageName(ctx context.Context, node, id string) (string, error) {
	if !ValidUUID(id) {
		return "", fmt.Errorf("invalid image UUID %q", id)
	}
	out, err := c.run(ctx, node, "imgadm show "+id, nil)
	if err != nil {
		return "", fmt.Errorf("imgadm show: %w", err)
	}
	var m struct {
		Name string `json:"name"`
	}
	if err := json.Unmarshal(out, &m); err != nil {
		return "", fmt.Errorf("parsing imgadm show output: %w", err)
	}
	return m.Name, nil
}
