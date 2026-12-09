package provider

import (
	"context"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

// NICs are matched by interface name (netN and ethN alike), disks by
// position. vmadm picks a NIC to change by MAC and a disk by path, which
// come from the VM as vmadm reports it now.

func setStr(p, s types.String) *string {
	if p.IsUnknown() || p.IsNull() || p.Equal(s) {
		return nil
	}
	v := p.ValueString()
	return &v
}

func setBool(p, s types.Bool) *bool {
	if p.IsUnknown() || p.IsNull() || p.Equal(s) {
		return nil
	}
	v := p.ValueBool()
	return &v
}

func setInt64(p, s types.Int64) *int64 {
	if p.IsUnknown() || p.IsNull() || p.Equal(s) {
		return nil
	}
	v := p.ValueInt64()
	return &v
}

func setList(ctx context.Context, p, s types.List, diags *diag.Diagnostics) *[]string {
	if p.IsUnknown() || p.IsNull() || p.Equal(s) {
		return nil
	}
	l := listStrings(ctx, p, diags)
	if l == nil {
		l = []string{}
	}
	return &l
}

func nicList(ctx context.Context, l types.List, diags *diag.Diagnostics) []nicModel {
	var out []nicModel
	if !l.IsNull() && !l.IsUnknown() {
		diags.Append(l.ElementsAs(ctx, &out, false)...)
	}
	return out
}

func diskList(ctx context.Context, l types.List, diags *diag.Diagnostics) []diskModel {
	var out []diskModel
	if !l.IsNull() && !l.IsUnknown() {
		diags.Append(l.ElementsAs(ctx, &out, false)...)
	}
	return out
}

// nicUpdates adds to u the NIC changes that turn state into plan. A plan
// without nics leaves the VM's NICs alone.
func nicUpdates(ctx context.Context, plan, state types.List, live []smartos.NIC, u *smartos.MachineUpdate, diags *diag.Diagnostics) {
	if plan.IsNull() || plan.IsUnknown() {
		return
	}
	prior := map[string]nicModel{}
	for _, s := range nicList(ctx, state, diags) {
		prior[canonicalInterface(s.Interface.ValueString())] = s
	}
	planned := map[string]bool{}
	for _, p := range nicList(ctx, plan, diags) {
		key := canonicalInterface(p.Interface.ValueString())
		planned[key] = true
		var cur *smartos.NIC
		for i := range live {
			if canonicalInterface(live[i].Interface) == key {
				cur = &live[i]
				break
			}
		}
		if cur == nil {
			n := p.toAPI(ctx, diags)
			n.MAC = ""
			u.AddNICs = append(u.AddNICs, n)
			continue
		}
		s, ok := prior[key]
		if !ok {
			s = nicFromAPI(*cur)
		}
		upd := smartos.NICUpdate{
			MAC:                    cur.MAC,
			AllowIPSpoofing:        setBool(p.AllowIPSpoofing, s.AllowIPSpoofing),
			AllowMACSpoofing:       setBool(p.AllowMACSpoofing, s.AllowMACSpoofing),
			AllowRestrictedTraffic: setBool(p.AllowRestrictedTraffic, s.AllowRestrictedTraffic),
			Gateways:               setList(ctx, p.Gateways, s.Gateways, diags),
			IPs:                    setList(ctx, p.IPs, s.IPs, diags),
			Model:                  setStr(p.Model, s.Model),
			NICTag:                 setStr(p.NICTag, s.NICTag),
			Primary:                setBool(p.Primary, s.Primary),
			VLANID:                 setInt64(p.VLANID, s.VLANID),
			VRRPPrimaryIP:          setStr(p.VRRPPrimaryIP, s.VRRPPrimaryIP),
			VRRPVRID:               setInt64(p.VRRPVRID, s.VRRPVRID),
		}
		// vmadm moves the primary flag itself: clearing it is not a change.
		if upd.Primary != nil && !*upd.Primary {
			upd.Primary = nil
		}
		if upd != (smartos.NICUpdate{MAC: cur.MAC}) {
			u.UpdateNICs = append(u.UpdateNICs, upd)
		}
	}
	for _, n := range live {
		if !planned[canonicalInterface(n.Interface)] {
			u.RemoveNICs = append(u.RemoveNICs, n.MAC)
		}
	}
}

// diskUpdates adds to u the disk changes that turn state into plan. A plan
// without disks leaves the VM's disks alone. Shrinking is refused at plan
// time (it replaces the VM), so it is an error here.
func diskUpdates(ctx context.Context, plan, state types.List, live []smartos.Disk, u *smartos.MachineUpdate, diags *diag.Diagnostics) {
	if plan.IsNull() || plan.IsUnknown() {
		return
	}
	planned := diskList(ctx, plan, diags)
	prior := diskList(ctx, state, diags)
	for i, p := range planned {
		if i >= len(live) {
			u.AddDisks = append(u.AddDisks, p.toAPI())
			continue
		}
		s := diskFromAPI(live[i])
		if i < len(prior) {
			s = prior[i]
		}
		upd := smartos.DiskUpdate{
			Path:        live[i].Path,
			Boot:        setBool(p.Boot, s.Boot),
			Compression: setStr(p.Compression, s.Compression),
			Model:       setStr(p.Model, s.Model),
			Size:        setInt64(p.Size, s.Size),
		}
		if upd.Size != nil && !s.Size.IsNull() && !s.Size.IsUnknown() && *upd.Size < s.Size.ValueInt64() {
			diags.AddAttributeError(path.Root("disks").AtListIndex(i).AtName("size"), "Disk cannot shrink",
				fmt.Sprintf("Disk %d is %d MiB; vmadm refuses to shrink it to %d MiB.", i, s.Size.ValueInt64(), *upd.Size))
			continue
		}
		if upd != (smartos.DiskUpdate{Path: live[i].Path}) {
			u.UpdateDisks = append(u.UpdateDisks, upd)
		}
	}
	for i := len(planned); i < len(live); i++ {
		u.RemoveDisks = append(u.RemoveDisks, live[i].Path)
	}
}

// planNICs completes the planned NICs of an existing VM. Plan modifiers on
// nested attributes go by list position, but NICs are matched by interface,
// so the computed attributes of each NIC the configuration names are taken
// from the NIC of the same interface in state, or left unknown for a new
// one. A NIC set primary takes the flag from the others, as vmadm does.
func planNICs(ctx context.Context, config, state machineModel, resp *resource.ModifyPlanResponse) {
	if config.NICs.IsNull() || config.NICs.IsUnknown() || state.NICs.IsNull() {
		return
	}
	diags := &resp.Diagnostics
	prior := map[string]nicModel{}
	for _, s := range nicList(ctx, state.NICs, diags) {
		prior[canonicalInterface(s.Interface.ValueString())] = s
	}
	cfg := nicList(ctx, config.NICs, diags)
	primarySet, membersChanged := false, len(cfg) != len(prior)
	for _, c := range cfg {
		if c.Primary.ValueBool() {
			primarySet = true
		}
		if _, ok := prior[canonicalInterface(c.Interface.ValueString())]; !ok {
			membersChanged = true
		}
	}

	out := make([]nicModel, 0, len(cfg))
	for _, c := range cfg {
		s, ok := prior[canonicalInterface(c.Interface.ValueString())]
		str := func(v, sv types.String) types.String {
			switch {
			case !v.IsNull():
				return v
			case ok:
				return sv
			}
			return types.StringUnknown()
		}
		boolean := func(v, sv types.Bool) types.Bool {
			switch {
			case !v.IsNull():
				return v
			case ok:
				return sv
			}
			return types.BoolUnknown()
		}
		integer := func(v, sv types.Int64) types.Int64 {
			switch {
			case !v.IsNull():
				return v
			case ok:
				return sv
			}
			return types.Int64Unknown()
		}
		n := nicModel{
			Interface:              c.Interface,
			NICTag:                 c.NICTag,
			IPs:                    c.IPs,
			Gateways:               c.Gateways,
			Model:                  str(c.Model, s.Model),
			Primary:                boolean(c.Primary, s.Primary),
			MAC:                    str(types.StringNull(), s.MAC),
			VLANID:                 integer(c.VLANID, s.VLANID),
			AllowIPSpoofing:        boolean(c.AllowIPSpoofing, s.AllowIPSpoofing),
			AllowMACSpoofing:       boolean(c.AllowMACSpoofing, s.AllowMACSpoofing),
			AllowRestrictedTraffic: boolean(c.AllowRestrictedTraffic, s.AllowRestrictedTraffic),
			VRRPVRID:               integer(c.VRRPVRID, s.VRRPVRID),
			VRRPPrimaryIP:          str(c.VRRPPrimaryIP, s.VRRPPrimaryIP),
		}
		if c.Gateways.IsNull() {
			n.Gateways = s.Gateways
			if !ok {
				n.Gateways = types.ListUnknown(types.StringType)
			}
		}
		if c.Primary.IsNull() {
			switch {
			case primarySet:
				n.Primary = types.BoolValue(false)
			case membersChanged:
				n.Primary = types.BoolUnknown()
			}
		}
		out = append(out, n)
	}
	l, d := types.ListValueFrom(ctx, types.ObjectType{AttrTypes: nicAttrTypes}, out)
	diags.Append(d...)
	if diags.HasError() {
		return
	}
	diags.Append(resp.Plan.SetAttribute(ctx, path.Root("nics"), l)...)
	if !l.Equal(state.NICs) {
		diags.Append(resp.Plan.SetAttribute(ctx, path.Root("primary_ip"), types.StringUnknown())...)
	}
}

// planDisks checks the planned disks of an existing HVM. Changing a disk's
// image replaces the VM, and so does shrinking one, which vmadm refuses.
// Adding or growing a disk needs room in flexible_disk_size: without it,
// vmadm sizes the VM's dataset to fit only the disks it was created with.
func planDisks(ctx context.Context, plan, state machineModel, resp *resource.ModifyPlanResponse) {
	if plan.Disks.IsNull() || plan.Disks.IsUnknown() || state.Disks.IsNull() {
		return
	}
	diags := &resp.Diagnostics
	planned := diskList(ctx, plan.Disks, diags)
	prior := diskList(ctx, state.Disks, diags)
	needsRoom, total, totalKnown := false, int64(0), true
	for i, p := range planned {
		if p.Size.IsUnknown() || p.Size.IsNull() {
			totalKnown = false
		} else {
			total += p.Size.ValueInt64()
		}
		if i >= len(prior) {
			needsRoom = true
			continue
		}
		s := prior[i]
		if !p.ImageUUID.IsUnknown() && !p.ImageUUID.Equal(s.ImageUUID) {
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("disks").AtListIndex(i).AtName("image_uuid"))
		}
		if p.Size.IsUnknown() || p.Size.IsNull() || s.Size.IsNull() || s.Size.IsUnknown() {
			continue
		}
		switch {
		case p.Size.ValueInt64() < s.Size.ValueInt64():
			resp.RequiresReplace = append(resp.RequiresReplace, path.Root("disks").AtListIndex(i).AtName("size"))
		case p.Size.ValueInt64() > s.Size.ValueInt64():
			needsRoom = true
		}
	}
	if !needsRoom || len(resp.RequiresReplace) > 0 {
		return
	}
	switch {
	case plan.FlexibleDiskSize.IsNull():
		diags.AddAttributeError(path.Root("flexible_disk_size"), "Disks need flexible_disk_size to grow",
			"Adding or growing a disk of an existing VM needs flexible_disk_size, in MiB, at least the total size of its disks: "+
				"without it vmadm sizes the VM's dataset to fit only the disks it was created with. "+
				"Set flexible_disk_size, or replace the VM to change its disks (with -replace).")
	case totalKnown && !plan.FlexibleDiskSize.IsUnknown() && total > plan.FlexibleDiskSize.ValueInt64():
		diags.AddAttributeError(path.Root("flexible_disk_size"), "Disks do not fit in flexible_disk_size",
			fmt.Sprintf("The disks total %d MiB, more than flexible_disk_size (%d MiB).", total, plan.FlexibleDiskSize.ValueInt64()))
	}
}
