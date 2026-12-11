package provider

import (
	"context"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework/attr"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

type nicModel struct {
	Interface              types.String `tfsdk:"interface"`
	NICTag                 types.String `tfsdk:"nic_tag"`
	IPs                    types.List   `tfsdk:"ips"`
	Gateways               types.List   `tfsdk:"gateways"`
	Model                  types.String `tfsdk:"model"`
	Primary                types.Bool   `tfsdk:"primary"`
	MAC                    types.String `tfsdk:"mac"`
	VLANID                 types.Int64  `tfsdk:"vlan_id"`
	AllowIPSpoofing        types.Bool   `tfsdk:"allow_ip_spoofing"`
	AllowMACSpoofing       types.Bool   `tfsdk:"allow_mac_spoofing"`
	AllowRestrictedTraffic types.Bool   `tfsdk:"allow_restricted_traffic"`
	VRRPVRID               types.Int64  `tfsdk:"vrrp_vrid"`
	VRRPPrimaryIP          types.String `tfsdk:"vrrp_primary_ip"`
}

var nicAttrTypes = map[string]attr.Type{
	"interface":                types.StringType,
	"nic_tag":                  types.StringType,
	"ips":                      types.ListType{ElemType: types.StringType},
	"gateways":                 types.ListType{ElemType: types.StringType},
	"model":                    types.StringType,
	"primary":                  types.BoolType,
	"mac":                      types.StringType,
	"vlan_id":                  types.Int64Type,
	"allow_ip_spoofing":        types.BoolType,
	"allow_mac_spoofing":       types.BoolType,
	"allow_restricted_traffic": types.BoolType,
	"vrrp_vrid":                types.Int64Type,
	"vrrp_primary_ip":          types.StringType,
}

type diskModel struct {
	Boot        types.Bool   `tfsdk:"boot"`
	Compression types.String `tfsdk:"compression"`
	ImageUUID   types.String `tfsdk:"image_uuid"`
	ImageSize   types.Int64  `tfsdk:"image_size"`
	Model       types.String `tfsdk:"model"`
	Size        types.Int64  `tfsdk:"size"`
}

var diskAttrTypes = map[string]attr.Type{
	"boot":        types.BoolType,
	"compression": types.StringType,
	"image_uuid":  types.StringType,
	"image_size":  types.Int64Type,
	"model":       types.StringType,
	"size":        types.Int64Type,
}

func strPtr(v types.String) *string {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	s := v.ValueString()
	return &s
}

func strOr(v types.String, def string) *string {
	if p := strPtr(v); p != nil {
		return p
	}
	return &def
}

func int64Or(v types.Int64, def int64) *int64 {
	if p := int64Ptr(v); p != nil {
		return p
	}
	return &def
}

func boolPtr(v types.Bool) *bool {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	b := v.ValueBool()
	return &b
}

func int64Ptr(v types.Int64) *int64 {
	if v.IsNull() || v.IsUnknown() {
		return nil
	}
	n := v.ValueInt64()
	return &n
}

func strValue(p *string) types.String {
	if p == nil {
		return types.StringNull()
	}
	return types.StringValue(*p)
}

func nonEmpty(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}

func boolValue(p *bool) types.Bool {
	if p == nil {
		return types.BoolNull()
	}
	return types.BoolValue(*p)
}

func int64Value(p *int64) types.Int64 {
	if p == nil {
		return types.Int64Null()
	}
	return types.Int64Value(*p)
}

func stringList(s []string) types.List {
	if s == nil {
		return types.ListNull(types.StringType)
	}
	elems := make([]attr.Value, len(s))
	for i, v := range s {
		elems[i] = types.StringValue(v)
	}
	return types.ListValueMust(types.StringType, elems)
}

func stringMap(m map[string]string) types.Map {
	elems := make(map[string]attr.Value, len(m))
	for k, v := range m {
		elems[k] = types.StringValue(v)
	}
	return types.MapValueMust(types.StringType, elems)
}

func listStrings(ctx context.Context, l types.List, diags *diag.Diagnostics) []string {
	if l.IsNull() || l.IsUnknown() {
		return nil
	}
	out := []string{}
	diags.Append(l.ElementsAs(ctx, &out, false)...)
	return out
}

// toMachine builds the vmadm create payload from a plan.
func (p machineModel) toMachine(ctx context.Context) (smartos.Machine, diag.Diagnostics) {
	var diags diag.Diagnostics
	m := smartos.Machine{
		Alias:             strPtr(p.Alias),
		Autoboot:          boolPtr(p.Autoboot),
		BhyveExtraOpts:    strPtr(p.BhyveExtraOpts),
		Bootrom:           strPtr(p.Bootrom),
		Brand:             p.Brand.ValueString(),
		CPUCap:            int64Ptr(p.CPUCap),
		DNSDomain:         strPtr(p.DNSDomain),
		FlexibleDiskSize:  int64Ptr(p.FlexibleDiskSize),
		Hostname:          strPtr(p.Hostname),
		ImageUUID:         strPtr(p.ImageUUID),
		KernelVersion:     strPtr(p.KernelVersion),
		MaintainResolvers: boolPtr(p.MaintainResolvers),
		MaxPhysicalMemory: int64Ptr(p.MaxPhysicalMemory),
		Quota:             int64Ptr(p.Quota),
		RAM:               int64Ptr(p.RAM),
		VCPUs:             int64Ptr(p.VCPUs),
		VNCPassword:       strPtr(p.VNCPassword),
		VNCPort:           int64Ptr(p.VNCPort),
	}
	if !p.CustomerMetadata.IsNull() && !p.CustomerMetadata.IsUnknown() {
		m.CustomerMetadata = map[string]string{}
		diags.Append(p.CustomerMetadata.ElementsAs(ctx, &m.CustomerMetadata, false)...)
	}
	if r := listStrings(ctx, p.Resolvers, &diags); r != nil {
		m.Resolvers = &r
	}

	var nics []nicModel
	if !p.NICs.IsNull() && !p.NICs.IsUnknown() {
		diags.Append(p.NICs.ElementsAs(ctx, &nics, false)...)
	}
	for _, n := range nics {
		m.NICs = append(m.NICs, n.toAPI(ctx, &diags))
	}

	var disks []diskModel
	if !p.Disks.IsNull() && !p.Disks.IsUnknown() {
		diags.Append(p.Disks.ElementsAs(ctx, &disks, false)...)
	}
	for _, d := range disks {
		m.Disks = append(m.Disks, d.toAPI())
	}
	return m, diags
}

func (n nicModel) toAPI(ctx context.Context, diags *diag.Diagnostics) smartos.NIC {
	return smartos.NIC{
		Interface:              n.Interface.ValueString(),
		NICTag:                 n.NICTag.ValueString(),
		IPs:                    listStrings(ctx, n.IPs, diags),
		Gateways:               listStrings(ctx, n.Gateways, diags),
		Model:                  strPtr(n.Model),
		Primary:                boolPtr(n.Primary),
		VLANID:                 int64Ptr(n.VLANID),
		AllowIPSpoofing:        boolPtr(n.AllowIPSpoofing),
		AllowMACSpoofing:       boolPtr(n.AllowMACSpoofing),
		AllowRestrictedTraffic: boolPtr(n.AllowRestrictedTraffic),
		VRRPVRID:               int64Ptr(n.VRRPVRID),
		VRRPPrimaryIP:          strPtr(n.VRRPPrimaryIP),
	}
}

func (d diskModel) toAPI() smartos.Disk {
	return smartos.Disk{
		Boot:        boolPtr(d.Boot),
		Compression: strPtr(d.Compression),
		ImageUUID:   strPtr(d.ImageUUID),
		ImageSize:   int64Ptr(d.ImageSize),
		Model:       strPtr(d.Model),
		Size:        int64Ptr(d.Size),
	}
}

// How a value read from vmadm is combined with the one Terraform has.
type mergeMode int

const (
	// afterApply keeps every planned value that is known, as Terraform
	// requires, and fills the unknown ones from vmadm. A difference between
	// the two shows up as drift on the next refresh.
	afterApply mergeMode = iota
	// afterRefresh takes what vmadm reports, so drift is detected, but keeps
	// the prior value of a property vmadm leaves out of its output (such as
	// ram or vcpus on brands that do not use them).
	afterRefresh
)

type tfValue interface {
	IsNull() bool
	IsUnknown() bool
}

func pick[T tfValue](mode mergeMode, have, api T) T {
	if mode == afterApply {
		if have.IsUnknown() {
			return api
		}
		return have
	}
	if api.IsNull() {
		return have
	}
	return api
}

// applyResult fills the unknown values of a plan from the VM vmadm created
// or updated.
func (p *machineModel) applyResult(ctx context.Context, node string, m *smartos.Machine) diag.Diagnostics {
	return p.merge(ctx, afterApply, node, m)
}

// refresh updates prior state from the VM as vmadm reports it.
func (p *machineModel) refresh(ctx context.Context, node string, m *smartos.Machine) diag.Diagnostics {
	return p.merge(ctx, afterRefresh, node, m)
}

func (p *machineModel) merge(ctx context.Context, mode mergeMode, node string, m *smartos.Machine) diag.Diagnostics {
	var diags diag.Diagnostics
	customer, terraform := smartos.SplitMetadata(m.CustomerMetadata)

	// Identity and computed-only attributes always come from vmadm.
	p.ID = types.StringValue(machineID(node, m.UUID))
	p.UUID = types.StringValue(m.UUID)
	p.NodeName = types.StringValue(node)
	p.Metadata = stringMap(terraform)
	p.PrimaryIP = types.StringValue(m.PrimaryIP())

	p.Alias = pick(mode, p.Alias, strValue(m.Alias))
	p.Autoboot = pick(mode, p.Autoboot, boolValue(m.Autoboot))
	p.Brand = pick(mode, p.Brand, nonEmpty(m.Brand))
	p.CPUCap = pick(mode, p.CPUCap, int64Value(m.CPUCap))
	p.CustomerMetadata = pick(mode, p.CustomerMetadata, stringMap(customer))
	p.DNSDomain = pick(mode, p.DNSDomain, strValue(m.DNSDomain))
	p.Hostname = pick(mode, p.Hostname, strValue(m.Hostname))
	p.ImageUUID = pick(mode, p.ImageUUID, strValue(m.ImageUUID))
	p.KernelVersion = pick(mode, p.KernelVersion, strValue(m.KernelVersion))
	p.MaintainResolvers = pick(mode, p.MaintainResolvers, boolValue(m.MaintainResolvers))
	p.MaxPhysicalMemory = pick(mode, p.MaxPhysicalMemory, int64Value(m.MaxPhysicalMemory))
	p.Quota = pick(mode, p.Quota, int64Value(m.Quota))
	p.RAM = pick(mode, p.RAM, int64Value(m.RAM))
	p.VCPUs = pick(mode, p.VCPUs, int64Value(m.VCPUs))
	p.BhyveExtraOpts = pick(mode, p.BhyveExtraOpts, strValue(m.BhyveExtraOpts))
	// A bootrom left out of the configuration is vmadm's to choose: bios by
	// default, which vmadm reports once it has been set, or the bootrom the
	// image requires (uefi for NoCloud images). Report it only when managed.
	if !p.Bootrom.IsNull() {
		p.Bootrom = pick(mode, p.Bootrom, strValue(m.Bootrom))
	}
	// vmadm adds the CIDATA disk of a NoCloud image to the flexible_disk_size
	// it is created with: that is still the size asked for.
	fds := int64Value(m.FlexibleDiskSize)
	if m.FlexibleDiskSize != nil && m.NoCloudDiskSize > 0 && !p.FlexibleDiskSize.IsNull() && !p.FlexibleDiskSize.IsUnknown() &&
		*m.FlexibleDiskSize == p.FlexibleDiskSize.ValueInt64()+m.NoCloudDiskSize {
		fds = p.FlexibleDiskSize
	}
	p.FlexibleDiskSize = pick(mode, p.FlexibleDiskSize, fds)
	p.VNCPassword = pick(mode, p.VNCPassword, strValue(m.VNCPassword))
	p.VNCPort = pick(mode, p.VNCPort, int64Value(m.VNCPort))
	var resolvers []string
	if m.Resolvers != nil {
		resolvers = *m.Resolvers
	}
	p.Resolvers = pick(mode, p.Resolvers, stringList(resolvers))

	p.NICs = mergeNICs(ctx, mode, p.NICs, m.NICs, m.Brand == "lx", &diags)
	p.Disks = mergeDisks(ctx, mode, p.Disks, m.Disks, &diags)
	return diags
}

func nullNIC() nicModel {
	return nicModel{
		IPs:      types.ListNull(types.StringType),
		Gateways: types.ListNull(types.StringType),
	}
}

func nicFromAPI(n smartos.NIC) nicModel {
	return nicModel{
		Interface:              nonEmpty(n.Interface),
		NICTag:                 nonEmpty(n.NICTag),
		IPs:                    stringList(n.IPs),
		Gateways:               stringList(n.Gateways),
		Model:                  strValue(n.Model),
		Primary:                boolValue(n.Primary),
		MAC:                    nonEmpty(n.MAC),
		VLANID:                 int64Value(n.VLANID),
		AllowIPSpoofing:        boolValue(n.AllowIPSpoofing),
		AllowMACSpoofing:       boolValue(n.AllowMACSpoofing),
		AllowRestrictedTraffic: boolValue(n.AllowRestrictedTraffic),
		VRRPVRID:               int64Value(n.VRRPVRID),
		VRRPPrimaryIP:          strValue(n.VRRPPrimaryIP),
	}
}

// sameInterface reports whether two NIC interface names are equivalent.
// vmadm stores the netN of an lx zone as ethN, the name Linux uses.
func sameInterface(a, b types.String) bool {
	if a.Equal(b) {
		return true
	}
	if a.IsNull() || a.IsUnknown() || b.IsNull() || b.IsUnknown() {
		return false
	}
	return canonicalInterface(a.ValueString()) == canonicalInterface(b.ValueString())
}

func canonicalInterface(s string) string {
	if rest, ok := strings.CutPrefix(s, "eth"); ok {
		return "net" + rest
	}
	return s
}

func mergeNIC(mode mergeMode, have, api nicModel) nicModel {
	iface := pick(mode, have.Interface, api.Interface)
	if sameInterface(have.Interface, api.Interface) {
		iface = have.Interface // keep the name as configured
	}
	out := nicModel{
		Interface:              iface,
		NICTag:                 pick(mode, have.NICTag, api.NICTag),
		IPs:                    pick(mode, have.IPs, api.IPs),
		Gateways:               pick(mode, have.Gateways, api.Gateways),
		Model:                  pick(mode, have.Model, api.Model),
		Primary:                pick(mode, have.Primary, api.Primary),
		MAC:                    pick(mode, have.MAC, api.MAC),
		VLANID:                 pick(mode, have.VLANID, api.VLANID),
		AllowIPSpoofing:        pick(mode, have.AllowIPSpoofing, api.AllowIPSpoofing),
		AllowMACSpoofing:       pick(mode, have.AllowMACSpoofing, api.AllowMACSpoofing),
		AllowRestrictedTraffic: pick(mode, have.AllowRestrictedTraffic, api.AllowRestrictedTraffic),
		VRRPVRID:               pick(mode, have.VRRPVRID, api.VRRPVRID),
		VRRPPrimaryIP:          pick(mode, have.VRRPPrimaryIP, api.VRRPPrimaryIP),
	}
	if out.MAC.IsUnknown() { // computed-only: never leave unknown
		out.MAC = api.MAC
	}
	return out
}

// lx says the NICs belong to an lx zone, whose netN vmadm reports as ethN:
// those are recorded as netN unless the prior state already names them.
func mergeNICs(ctx context.Context, mode mergeMode, have types.List, api []smartos.NIC, lx bool, diags *diag.Diagnostics) types.List {
	objType := types.ObjectType{AttrTypes: nicAttrTypes}
	var prior []nicModel
	if !have.IsNull() && !have.IsUnknown() {
		diags.Append(have.ElementsAs(ctx, &prior, false)...)
	}

	var out []nicModel
	switch {
	case mode == afterApply && have.IsNull():
		return types.ListNull(objType)
	case mode == afterApply && !have.IsUnknown():
		// The planned list decides the length; vmadm fills in the rest.
		for i, n := range prior {
			a := nullNIC()
			if i < len(api) {
				a = nicFromAPI(api[i])
			}
			out = append(out, mergeNIC(mode, n, a))
		}
	default:
		if len(api) == 0 {
			return types.ListNull(objType)
		}
		for i, a := range api {
			h := nullNIC()
			if i < len(prior) {
				h = prior[i]
			}
			if lx && h.Interface.IsNull() {
				a.Interface = canonicalInterface(a.Interface)
			}
			out = append(out, mergeNIC(afterRefresh, h, nicFromAPI(a)))
		}
	}
	l, d := types.ListValueFrom(ctx, objType, out)
	diags.Append(d...)
	return l
}

func diskFromAPI(d smartos.Disk) diskModel {
	return diskModel{
		Boot:        boolValue(d.Boot),
		Compression: strValue(d.Compression),
		ImageUUID:   strValue(d.ImageUUID),
		ImageSize:   int64Value(d.ImageSize),
		Model:       strValue(d.Model),
		Size:        int64Value(d.Size),
	}
}

func mergeDisk(mode mergeMode, have, api diskModel) diskModel {
	return diskModel{
		Boot:        pick(mode, have.Boot, api.Boot),
		Compression: pick(mode, have.Compression, api.Compression),
		ImageUUID:   pick(mode, have.ImageUUID, api.ImageUUID),
		ImageSize:   pick(mode, have.ImageSize, api.ImageSize),
		Model:       pick(mode, have.Model, api.Model),
		Size:        pick(mode, have.Size, api.Size),
	}
}

func mergeDisks(ctx context.Context, mode mergeMode, have types.List, api []smartos.Disk, diags *diag.Diagnostics) types.List {
	objType := types.ObjectType{AttrTypes: diskAttrTypes}
	var prior []diskModel
	if !have.IsNull() && !have.IsUnknown() {
		diags.Append(have.ElementsAs(ctx, &prior, false)...)
	}

	var out []diskModel
	switch {
	case mode == afterApply && have.IsNull():
		return types.ListNull(objType)
	case mode == afterApply && !have.IsUnknown():
		for i, d := range prior {
			var a diskModel
			if i < len(api) {
				a = diskFromAPI(api[i])
			}
			out = append(out, mergeDisk(mode, d, a))
		}
	default:
		if len(api) == 0 {
			return types.ListNull(objType)
		}
		for i, a := range api {
			var h diskModel
			if i < len(prior) {
				h = prior[i]
			}
			out = append(out, mergeDisk(afterRefresh, h, diskFromAPI(a)))
		}
	}
	l, d := types.ListValueFrom(ctx, objType, out)
	diags.Append(d...)
	return l
}
