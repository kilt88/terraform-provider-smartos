// Package smartos drives vmadm(8) and imgadm(8) on SmartOS global zones.
package smartos

import (
	"strings"
)

// Machine is the subset of a vmadm(8) VM object that the provider manages.
// Field names and JSON keys follow the PROPERTIES section of vmadm(8).
// Pointers distinguish "not set" from a zero value, so that payloads only
// carry what the caller asked for and vmadm defaults apply to the rest.
type Machine struct {
	UUID              string            `json:"uuid,omitempty"`
	Alias             *string           `json:"alias,omitempty"`
	Autoboot          *bool             `json:"autoboot,omitempty"`
	Brand             string            `json:"brand,omitempty"`
	CPUCap            *int64            `json:"cpu_cap,omitempty"`
	CustomerMetadata  map[string]string `json:"customer_metadata,omitempty"`
	Disks             []Disk            `json:"disks,omitempty"`
	ImageUUID         *string           `json:"image_uuid,omitempty"`
	KernelVersion     *string           `json:"kernel_version,omitempty"`
	MaintainResolvers *bool             `json:"maintain_resolvers,omitempty"`
	MaxPhysicalMemory *int64            `json:"max_physical_memory,omitempty"`
	NICs              []NIC             `json:"nics,omitempty"`
	Quota             *int64            `json:"quota,omitempty"`
	RAM               *int64            `json:"ram,omitempty"`
	Resolvers         *[]string         `json:"resolvers,omitempty"`
	VCPUs             *int64            `json:"vcpus,omitempty"`
	State             string            `json:"state,omitempty"`
}

// MachineUpdate is the payload for `vmadm update`. Only set fields change.
type MachineUpdate struct {
	Alias                  *string           `json:"alias,omitempty"`
	Autoboot               *bool             `json:"autoboot,omitempty"`
	CPUCap                 *int64            `json:"cpu_cap,omitempty"`
	MaintainResolvers      *bool             `json:"maintain_resolvers,omitempty"`
	MaxPhysicalMemory      *int64            `json:"max_physical_memory,omitempty"`
	Quota                  *int64            `json:"quota,omitempty"`
	Resolvers              *[]string         `json:"resolvers,omitempty"`
	SetCustomerMetadata    map[string]string `json:"set_customer_metadata,omitempty"`
	RemoveCustomerMetadata []string          `json:"remove_customer_metadata,omitempty"`
}

// IsEmpty reports whether the update would change nothing.
func (u MachineUpdate) IsEmpty() bool {
	return u.Alias == nil && u.Autoboot == nil && u.CPUCap == nil &&
		u.MaintainResolvers == nil && u.MaxPhysicalMemory == nil &&
		u.Quota == nil && u.Resolvers == nil &&
		len(u.SetCustomerMetadata) == 0 && len(u.RemoveCustomerMetadata) == 0
}

// NIC is one entry of a VM's nics array.
type NIC struct {
	AllowIPSpoofing        *bool    `json:"allow_ip_spoofing,omitempty"`
	AllowMACSpoofing       *bool    `json:"allow_mac_spoofing,omitempty"`
	AllowRestrictedTraffic *bool    `json:"allow_restricted_traffic,omitempty"`
	Gateways               []string `json:"gateways,omitempty"`
	Interface              string   `json:"interface,omitempty"`
	IP                     string   `json:"ip,omitempty"`
	IPs                    []string `json:"ips,omitempty"`
	MAC                    string   `json:"mac,omitempty"`
	Model                  *string  `json:"model,omitempty"`
	NICTag                 string   `json:"nic_tag,omitempty"`
	Primary                *bool    `json:"primary,omitempty"`
	VLANID                 *int64   `json:"vlan_id,omitempty"`
	VRRPPrimaryIP          *string  `json:"vrrp_primary_ip,omitempty"`
	VRRPVRID               *int64   `json:"vrrp_vrid,omitempty"`
}

// Disk is one entry of an HVM VM's disks array.
type Disk struct {
	Boot        *bool   `json:"boot,omitempty"`
	Compression *string `json:"compression,omitempty"`
	ImageSize   *int64  `json:"image_size,omitempty"`
	ImageUUID   *string `json:"image_uuid,omitempty"`
	Model       *string `json:"model,omitempty"`
	Size        *int64  `json:"size,omitempty"`
}

// TerraformMetadataPrefix marks customer_metadata keys that a guest (or a
// provisioner) writes back for Terraform to read. They are reported in the
// computed "metadata" attribute rather than in customer_metadata.
const TerraformMetadataPrefix = "terraform:"

// SplitMetadata separates customer metadata into user-managed keys and the
// keys carrying TerraformMetadataPrefix (returned with the prefix removed).
func SplitMetadata(all map[string]string) (customer, terraform map[string]string) {
	customer = map[string]string{}
	terraform = map[string]string{}
	for k, v := range all {
		if strings.HasPrefix(k, TerraformMetadataPrefix) {
			terraform[strings.TrimPrefix(k, TerraformMetadataPrefix)] = v
		} else {
			customer[k] = v
		}
	}
	return customer, terraform
}

// PrimaryIP returns the address of the primary NIC (or the first NIC when
// none is flagged), without a prefix length. It is empty for DHCP or when
// the VM has no NICs.
func (m *Machine) PrimaryIP() string {
	var nic *NIC
	for i := range m.NICs {
		if m.NICs[i].Primary != nil && *m.NICs[i].Primary {
			nic = &m.NICs[i]
			break
		}
	}
	if nic == nil && len(m.NICs) > 0 {
		nic = &m.NICs[0]
	}
	if nic == nil {
		return ""
	}
	ip := nic.IP
	if ip == "" && len(nic.IPs) > 0 {
		ip = nic.IPs[0]
	}
	ip, _, _ = strings.Cut(ip, "/")
	if ip == "dhcp" || ip == "addrconf" {
		return ""
	}
	return ip
}
