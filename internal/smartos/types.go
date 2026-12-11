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
	BhyveExtraOpts    *string           `json:"bhyve_extra_opts,omitempty"`
	Bootrom           *string           `json:"bootrom,omitempty"`
	Brand             string            `json:"brand,omitempty"`
	CPUCap            *int64            `json:"cpu_cap,omitempty"`
	CustomerMetadata  map[string]string `json:"customer_metadata,omitempty"`
	Disks             []Disk            `json:"disks,omitempty"`
	DNSDomain         *string           `json:"dns_domain,omitempty"`
	FlexibleDiskSize  *int64            `json:"flexible_disk_size,omitempty"`
	Hostname          *string           `json:"hostname,omitempty"`
	ImageUUID         *string           `json:"image_uuid,omitempty"`
	InternalMetadata  map[string]any    `json:"internal_metadata,omitempty"`
	KernelVersion     *string           `json:"kernel_version,omitempty"`
	MaintainResolvers *bool             `json:"maintain_resolvers,omitempty"`
	MaxPhysicalMemory *int64            `json:"max_physical_memory,omitempty"`
	NICs              []NIC             `json:"nics,omitempty"`
	Quota             *int64            `json:"quota,omitempty"`
	RAM               *int64            `json:"ram,omitempty"`
	Resolvers         *[]string         `json:"resolvers,omitempty"`
	VCPUs             *int64            `json:"vcpus,omitempty"`
	VNCPassword       *string           `json:"vnc_password,omitempty"`
	VNCPort           *int64            `json:"vnc_port,omitempty"`
	State             string            `json:"state,omitempty"`
	BootTimestamp     string            `json:"boot_timestamp,omitempty"`

	// NoCloudDiskSize is the size in MiB of the CIDATA disk vmadm added for
	// a NoCloud image, which GetMachine leaves out of Disks. Never sent.
	NoCloudDiskSize int64 `json:"-"`
}

// MachineUpdate is the payload for `vmadm update`. Only set fields change.
// vmadm crashes on null values: clear a string with "" and a number with 0
// (see the Clear* values), which vmadm treats as removing the property.
type MachineUpdate struct {
	Alias                  *string           `json:"alias,omitempty"`
	Autoboot               *bool             `json:"autoboot,omitempty"`
	BhyveExtraOpts         *string           `json:"bhyve_extra_opts,omitempty"`
	Bootrom                *string           `json:"bootrom,omitempty"`
	CPUCap                 *int64            `json:"cpu_cap,omitempty"`
	DNSDomain              *string           `json:"dns_domain,omitempty"`
	FlexibleDiskSize       *int64            `json:"flexible_disk_size,omitempty"`
	Hostname               *string           `json:"hostname,omitempty"`
	MaintainResolvers      *bool             `json:"maintain_resolvers,omitempty"`
	MaxPhysicalMemory      *int64            `json:"max_physical_memory,omitempty"`
	Quota                  *int64            `json:"quota,omitempty"`
	RAM                    *int64            `json:"ram,omitempty"`
	Resolvers              *[]string         `json:"resolvers,omitempty"`
	VCPUs                  *int64            `json:"vcpus,omitempty"`
	VNCPassword            *string           `json:"vnc_password,omitempty"`
	VNCPort                *int64            `json:"vnc_port,omitempty"`
	SetCustomerMetadata    map[string]string `json:"set_customer_metadata,omitempty"`
	RemoveCustomerMetadata []string          `json:"remove_customer_metadata,omitempty"`

	AddNICs    []NIC       `json:"add_nics,omitempty"`
	UpdateNICs []NICUpdate `json:"update_nics,omitempty"`
	RemoveNICs []string    `json:"remove_nics,omitempty"` // MAC addresses

	AddDisks    []Disk       `json:"add_disks,omitempty"`
	UpdateDisks []DiskUpdate `json:"update_disks,omitempty"`
	RemoveDisks []string     `json:"remove_disks,omitempty"` // paths; vmadm destroys the zvol
}

// NICUpdate is an entry of update_nics: the NIC is picked by MAC and only the
// fields set change.
type NICUpdate struct {
	MAC                    string    `json:"mac"`
	AllowIPSpoofing        *bool     `json:"allow_ip_spoofing,omitempty"`
	AllowMACSpoofing       *bool     `json:"allow_mac_spoofing,omitempty"`
	AllowRestrictedTraffic *bool     `json:"allow_restricted_traffic,omitempty"`
	Gateways               *[]string `json:"gateways,omitempty"`
	IPs                    *[]string `json:"ips,omitempty"`
	Model                  *string   `json:"model,omitempty"`
	NICTag                 *string   `json:"nic_tag,omitempty"`
	Primary                *bool     `json:"primary,omitempty"`
	VLANID                 *int64    `json:"vlan_id,omitempty"`
	VRRPPrimaryIP          *string   `json:"vrrp_primary_ip,omitempty"`
	VRRPVRID               *int64    `json:"vrrp_vrid,omitempty"`
}

// DiskUpdate is an entry of update_disks: the disk is picked by path and only
// the fields set change. vmadm refuses to shrink a disk.
type DiskUpdate struct {
	Path        string  `json:"path"`
	Boot        *bool   `json:"boot,omitempty"`
	Compression *string `json:"compression,omitempty"`
	Model       *string `json:"model,omitempty"`
	Size        *int64  `json:"size,omitempty"`
}

// Values that clear a property in a MachineUpdate.
const (
	ClearString = ""
	ClearNumber = 0
	DefaultBoot = "bios" // bootrom without a value means bios
)

// IsEmpty reports whether the update would change nothing.
func (u MachineUpdate) IsEmpty() bool {
	return u.Alias == nil && u.Autoboot == nil && u.BhyveExtraOpts == nil &&
		u.Bootrom == nil && u.CPUCap == nil && u.DNSDomain == nil && u.Hostname == nil && u.FlexibleDiskSize == nil &&
		u.MaintainResolvers == nil && u.MaxPhysicalMemory == nil &&
		u.Quota == nil && u.RAM == nil && u.Resolvers == nil && u.VCPUs == nil &&
		u.VNCPassword == nil && u.VNCPort == nil &&
		len(u.SetCustomerMetadata) == 0 && len(u.RemoveCustomerMetadata) == 0 &&
		!u.ChangesNICs() && !u.ChangesDisks()
}

// ChangesNICs reports whether the update adds, changes or removes NICs.
func (u MachineUpdate) ChangesNICs() bool {
	return len(u.AddNICs) > 0 || len(u.UpdateNICs) > 0 || len(u.RemoveNICs) > 0
}

// ChangesDisks reports whether the update adds, changes or removes disks,
// which vmadm only allows while the VM is stopped.
func (u MachineUpdate) ChangesDisks() bool {
	return len(u.AddDisks) > 0 || len(u.UpdateDisks) > 0 || len(u.RemoveDisks) > 0
}

// NeedsReboot reports whether a running VM only picks up the update when it
// restarts: NIC changes on any brand, and on an HVM its bhyve command line,
// memory, CPUs and VNC.
func (u MachineUpdate) NeedsReboot(hvm bool) bool {
	if u.ChangesNICs() {
		return true
	}
	return hvm && (u.RAM != nil || u.VCPUs != nil || u.BhyveExtraOpts != nil ||
		u.Bootrom != nil || u.VNCPort != nil || u.VNCPassword != nil)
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
	// Path is the disk's zvol device, as vmadm reports it. Never sent.
	Path string `json:"path,omitempty"`
	Size *int64 `json:"size,omitempty"`
}

// NoCloudPathKey is the internal_metadata key under which vmadm records the
// CIDATA disk it adds to VMs from images tagged for cloud-init's NoCloud
// datasource.
const NoCloudPathKey = "cloudinit_nocloud_path"

// withoutNoCloudDisk drops the CIDATA disk vmadm adds for NoCloud images, so
// that callers see only the disks they asked for.
func (m *Machine) withoutNoCloudDisk() {
	path, _ := m.InternalMetadata[NoCloudPathKey].(string)
	if path == "" {
		return
	}
	disks := m.Disks[:0]
	for _, d := range m.Disks {
		if d.Path != path {
			disks = append(disks, d)
		} else if d.Size != nil {
			m.NoCloudDiskSize = *d.Size
		}
	}
	m.Disks = disks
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
