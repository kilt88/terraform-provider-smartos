package provider

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/hashicorp/terraform-plugin-framework-validators/int64validator"
	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/boolplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/int64planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/listplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/mapdefault"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/planmodifier"
	"github.com/hashicorp/terraform-plugin-framework/resource/schema/stringplanmodifier"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"
	"github.com/hashicorp/terraform-plugin-log/tflog"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

var (
	_ resource.Resource                = &machineResource{}
	_ resource.ResourceWithConfigure   = &machineResource{}
	_ resource.ResourceWithImportState = &machineResource{}
	_ resource.ResourceWithModifyPlan  = &machineResource{}
)

// NewMachineResource returns the smartos_machine resource.
func NewMachineResource() resource.Resource {
	return &machineResource{}
}

type machineResource struct {
	client *smartos.Client
}

type machineModel struct {
	ID                types.String `tfsdk:"id"`
	UUID              types.String `tfsdk:"uuid"`
	NodeName          types.String `tfsdk:"node_name"`
	SerialCode        types.String `tfsdk:"serial_code"`
	Alias             types.String `tfsdk:"alias"`
	Autoboot          types.Bool   `tfsdk:"autoboot"`
	BhyveExtraOpts    types.String `tfsdk:"bhyve_extra_opts"`
	Bootrom           types.String `tfsdk:"bootrom"`
	Brand             types.String `tfsdk:"brand"`
	CPUCap            types.Int64  `tfsdk:"cpu_cap"`
	CustomerMetadata  types.Map    `tfsdk:"customer_metadata"`
	Metadata          types.Map    `tfsdk:"metadata"`
	Disks             types.List   `tfsdk:"disks"`
	DNSDomain         types.String `tfsdk:"dns_domain"`
	FlexibleDiskSize  types.Int64  `tfsdk:"flexible_disk_size"`
	Hostname          types.String `tfsdk:"hostname"`
	ImageUUID         types.String `tfsdk:"image_uuid"`
	KernelVersion     types.String `tfsdk:"kernel_version"`
	MaintainResolvers types.Bool   `tfsdk:"maintain_resolvers"`
	MaxPhysicalMemory types.Int64  `tfsdk:"max_physical_memory"`
	NICs              types.List   `tfsdk:"nics"`
	PrimaryIP         types.String `tfsdk:"primary_ip"`
	Quota             types.Int64  `tfsdk:"quota"`
	RAM               types.Int64  `tfsdk:"ram"`
	Resolvers         types.List   `tfsdk:"resolvers"`
	VCPUs             types.Int64  `tfsdk:"vcpus"`
	VNCPassword       types.String `tfsdk:"vnc_password"`
	VNCPort           types.Int64  `tfsdk:"vnc_port"`
}

// Optional+Computed attributes keep their state value when left out of the
// configuration, so that values vmadm chose do not show up as changes.
func keepString() []planmodifier.String {
	return []planmodifier.String{stringplanmodifier.UseStateForUnknown()}
}
func keepBool() []planmodifier.Bool {
	return []planmodifier.Bool{boolplanmodifier.UseStateForUnknown()}
}
func keepInt64() []planmodifier.Int64 {
	return []planmodifier.Int64{int64planmodifier.UseStateForUnknown()}
}
func keepList() []planmodifier.List {
	return []planmodifier.List{listplanmodifier.UseStateForUnknown()}
}

func (r *machineResource) Metadata(_ context.Context, req resource.MetadataRequest, resp *resource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_machine"
}

func (r *machineResource) Schema(_ context.Context, _ resource.SchemaRequest, resp *resource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "A SmartOS zone or HVM, created with vmadm. Attribute names follow the PROPERTIES section of vmadm(8). " +
			"Optional attributes left unset take vmadm's default, which is then kept in state.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:      true,
				Description:   "\"<node_name>/<uuid>\". Use this form with import.",
				PlanModifiers: keepString(),
			},
			"uuid": schema.StringAttribute{
				Computed:      true,
				Description:   "The VM's UUID.",
				PlanModifiers: keepString(),
			},
			"node_name": schema.StringAttribute{
				Required:      true,
				Description:   "Node to create the VM on: a key of the provider's hosts.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"serial_code": schema.StringAttribute{
				Optional:      true,
				Description:   "Free-form value kept only in state. Changing it replaces the VM.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"alias": schema.StringAttribute{
				Required:    true,
				Description: "Name of the VM.",
			},
			"autoboot": schema.BoolAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Whether the VM boots with the node.",
				PlanModifiers: keepBool(),
			},
			"brand": schema.StringAttribute{
				Required:      true,
				Description:   "joyent, joyent-minimal, lx, bhyve, kvm or builder.",
				Validators:    []validator.String{stringvalidator.OneOf("joyent", "joyent-minimal", "lx", "bhyve", "kvm", "builder")},
				PlanModifiers: []planmodifier.String{stringplanmodifier.RequiresReplace()},
			},
			"cpu_cap": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "CPU cap, in percent of one CPU.",
				PlanModifiers: keepInt64(),
			},
			"customer_metadata": schema.MapAttribute{
				ElementType: types.StringType,
				Optional:    true,
				Computed:    true,
				Default:     mapdefault.StaticValue(types.MapValueMust(types.StringType, nil)),
				Description: "Metadata readable in the VM with mdata-get. Keys starting with \"" + smartos.TerraformMetadataPrefix +
					"\" are reserved for the metadata attribute. Images for cloud-init's NoCloud datasource ignore root_authorized_keys " +
					"and user-script: give them a cloud-config in \"cloud-init:user-data\" instead.",
			},
			"metadata": schema.MapAttribute{
				ElementType: types.StringType,
				Computed:    true,
				Description: "customer_metadata keys starting with \"" + smartos.TerraformMetadataPrefix +
					"\", with that prefix removed. A guest can publish values here with mdata-put.",
			},
			"hostname": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Hostname the VM is created with. vmadm's default is the UUID. " +
					"It can be changed in place: an HVM whose image uses SmartOS metadata normally applies it when it next restarts, a zone keeps its old name.",
				Validators:    []validator.String{stringvalidator.LengthAtMost(63), stringvalidator.RegexMatches(smartos.NamePattern, hostnameRule)},
				PlanModifiers: keepString(),
			},
			"dns_domain": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "DNS search domain. vmadm's default is \"local\" for a zone and none for an HVM, where cloud-init in the guest must apply it " +
					"(images for cloud-init's NoCloud datasource are not supported). " +
					"It can be changed in place: an lx zone or HVM normally applies it when it next restarts, a joyent zone keeps the one it was created with.",
				Validators:    []validator.String{stringvalidator.LengthAtMost(253), stringvalidator.RegexMatches(smartos.NamePattern, hostnameRule)},
				PlanModifiers: keepString(),
			},
			"image_uuid": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Image of a zone (joyent, joyent-minimal, lx). HVMs take their image on a disk. Imported if not installed.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"kernel_version": schema.StringAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Linux kernel version an lx zone reports. Defaults to the image's kernel_version tag.",
				PlanModifiers: []planmodifier.String{stringplanmodifier.UseStateForUnknown(), stringplanmodifier.RequiresReplace()},
			},
			"maintain_resolvers": schema.BoolAttribute{
				Optional:      true,
				Computed:      true,
				Description:   "Whether vmadm keeps the zone's /etc/resolv.conf in step with resolvers.",
				PlanModifiers: keepBool(),
			},
			"max_physical_memory": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "Memory limit in MiB.",
				PlanModifiers: keepInt64(),
			},
			"primary_ip": schema.StringAttribute{
				Computed:      true,
				Description:   "Address of the primary NIC, without prefix length. Empty for DHCP.",
				PlanModifiers: keepString(),
			},
			"quota": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "Quota on the zone's root dataset, in GiB.",
				PlanModifiers: keepInt64(),
			},
			"ram": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "Memory of an HVM in MiB. Changing it reboots a running VM. For zones it sets max_physical_memory.",
				PlanModifiers: keepInt64(),
			},
			"resolvers": schema.ListAttribute{
				ElementType:   types.StringType,
				Optional:      true,
				Computed:      true,
				Description:   "DNS resolvers.",
				PlanModifiers: keepList(),
			},
			"vcpus": schema.Int64Attribute{
				Optional:      true,
				Computed:      true,
				Description:   "Virtual CPUs of an HVM. Changing it reboots a running VM.",
				PlanModifiers: keepInt64(),
			},
			"bhyve_extra_opts": schema.StringAttribute{
				Optional:    true,
				Description: "Extra arguments appended to the bhyve command line (bhyve only; meant for debugging). Changing it reboots a running VM.",
			},
			"bootrom": schema.StringAttribute{
				Optional: true,
				Description: "Bootrom of a bhyve VM: bios or uefi. After creation it may also be a path inside the zone root. " +
					"Left unset, vmadm chooses: the bootrom the image requires (uefi for NoCloud images), or bios; it is then not tracked. " +
					"Changing it reboots a running VM.",
			},
			"flexible_disk_size": schema.Int64Attribute{
				Optional: true,
				Description: "Upper bound in MiB for the space a bhyve VM's disks and their snapshots may use; at least the sum of the disk sizes. " +
					"Snapshots need it. Changes apply live.",
				Validators: []validator.Int64{int64validator.AtLeast(1)},
			},
			"vnc_port": schema.Int64Attribute{
				Optional:    true,
				Description: "TCP port of the HVM's VNC console: 0 or unset picks a random port, -1 disables it. Changing it reboots a running VM.",
				Validators:  []validator.Int64{int64validator.AtLeast(-1)},
			},
			"vnc_password": schema.StringAttribute{
				Optional:  true,
				Sensitive: true,
				Description: "Password for the HVM's VNC console, at most 8 characters. Anyone with access to the global zone can read it. " +
					"Changing it reboots a running VM.",
				Validators: []validator.String{stringvalidator.LengthBetween(1, 8)},
			},
			"disks": schema.ListNestedAttribute{
				Optional: true,
				Description: "Disks of an HVM, matched by position: add and remove them at the end of the list. " +
					"Changing them stops a running VM, changes the disks and starts it again, since vmadm changes disks only while the VM is stopped. " +
					"Adding or growing a disk needs `flexible_disk_size` large enough for all of them. " +
					"Shrinking a disk or changing its image replaces the VM; removing one destroys its data.",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"boot":        schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: keepBool(), Description: "Boot from this disk."},
						"compression": schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepString(), Description: "ZFS compression, e.g. lz4 or off."},
						"image_uuid":  schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepString(), Description: "Image to clone the disk from. Imported if not installed."},
						"image_size":  schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt64(), Description: "Size of the image in MiB."},
						"model":       schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepString(), Description: "virtio, ide or scsi. Defaults to the image's disk_driver, or virtio."},
						"size":        schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt64(), Description: "Size in MiB."},
					},
				},
			},
			"nics": schema.ListNestedAttribute{
				Optional: true,
				Description: "Network interfaces, matched by `interface`. Adding, changing or removing one reboots a running VM, " +
					"which picks up NIC changes only when it restarts (zones as well as HVMs).",
				NestedObject: schema.NestedAttributeObject{
					Attributes: map[string]schema.Attribute{
						"interface": schema.StringAttribute{Required: true, Description: "Interface name, e.g. net0. In lx zones netN appears as ethN; either name may be used, and import records netN."},
						"nic_tag":   schema.StringAttribute{Required: true, Description: "NIC tag of the physical network."},
						"ips": schema.ListAttribute{
							ElementType: types.StringType, Required: true,
							Description: "Addresses with prefix length, or \"dhcp\" / \"addrconf\".",
						},
						"gateways": schema.ListAttribute{
							ElementType: types.StringType, Optional: true, Computed: true, PlanModifiers: keepList(),
							Description: "Default gateways.",
						},
						"model":                    schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepString(), Description: "NIC model of an HVM. Defaults to the boot image's nic_driver, or virtio."},
						"primary":                  schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: keepBool(), Description: "Whether this NIC holds the default route."},
						"mac":                      schema.StringAttribute{Computed: true, PlanModifiers: keepString(), Description: "MAC address."},
						"vlan_id":                  schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt64(), Description: "VLAN ID."},
						"allow_ip_spoofing":        schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: keepBool(), Description: "Allow sending from other IP addresses."},
						"allow_mac_spoofing":       schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: keepBool(), Description: "Allow sending from other MAC addresses."},
						"allow_restricted_traffic": schema.BoolAttribute{Optional: true, Computed: true, PlanModifiers: keepBool(), Description: "Allow non-IP and non-ARP traffic."},
						"vrrp_vrid":                schema.Int64Attribute{Optional: true, Computed: true, PlanModifiers: keepInt64(), Description: "VRRP virtual router ID."},
						"vrrp_primary_ip":          schema.StringAttribute{Optional: true, Computed: true, PlanModifiers: keepString(), Description: "Source address for VRRP advertisements."},
					},
				},
			},
		},
	}
}

func (r *machineResource) Configure(_ context.Context, req resource.ConfigureRequest, resp *resource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*smartos.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	r.client = client
}

func machineID(node, id string) string { return node + "/" + id }

func parseMachineID(id string) (node, vmUUID string, err error) {
	node, vmUUID, ok := strings.Cut(id, "/")
	if !ok || node == "" || !smartos.ValidUUID(vmUUID) {
		return "", "", fmt.Errorf("expected \"<node_name>/<uuid>\", got %q", id)
	}
	return node, vmUUID, nil
}

func (r *machineResource) Create(ctx context.Context, req resource.CreateRequest, resp *resource.CreateResponse) {
	var plan machineModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	if resp.Diagnostics.HasError() {
		return
	}

	m, diags := plan.toMachine(ctx)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	node := plan.NodeName.ValueString()
	id, err := r.client.CreateMachine(ctx, node, m)
	if err != nil {
		resp.Diagnostics.AddError("Unable to create machine", err.Error())
		if id == "" {
			return
		}
		// The VM exists although vmadm failed. Save it so that it is
		// tainted and replaced, rather than leaked.
		resp.Diagnostics.AddWarning("Machine left behind",
			fmt.Sprintf("vmadm failed but VM %s exists on node %q; it is saved as tainted and will be replaced on the next apply.", id, node))
	}

	got, gerr := r.client.GetMachine(ctx, node, id)
	if gerr != nil {
		resp.Diagnostics.AddError("Unable to read machine after create", fmt.Sprintf("VM %s on node %q: %s", id, node, gerr))
		return
	}
	resp.Diagnostics.Append(plan.applyResult(ctx, node, got)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

func (r *machineResource) Read(ctx context.Context, req resource.ReadRequest, resp *resource.ReadResponse) {
	var state machineModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	node, id, err := parseMachineID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid machine ID", err.Error())
		return
	}

	got, err := r.client.GetMachine(ctx, node, id)
	if errors.Is(err, smartos.ErrNotFound) {
		resp.State.RemoveResource(ctx)
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to read machine", err.Error())
		return
	}
	resp.Diagnostics.Append(state.refresh(ctx, node, got)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &state)...)
}

func (r *machineResource) Update(ctx context.Context, req resource.UpdateRequest, resp *resource.UpdateResponse) {
	var plan, state machineModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	node, id, err := parseMachineID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid machine ID", err.Error())
		return
	}

	cur, err := r.client.GetMachine(ctx, node, id)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read machine before update", err.Error())
		return
	}
	u, diags := updateFor(ctx, plan, state)
	nicUpdates(ctx, plan.NICs, state.NICs, cur.NICs, &u, &diags)
	diskUpdates(ctx, plan.Disks, state.Disks, cur.Disks, &u, &diags)
	resp.Diagnostics.Append(diags...)
	if resp.Diagnostics.HasError() {
		return
	}

	// Some changes take effect only when the VM restarts; ApplyUpdate does
	// that for a running VM.
	if _, err := r.client.ApplyUpdate(ctx, node, cur, u); err != nil {
		var restart *smartos.RestartError
		if errors.As(err, &restart) {
			resp.Diagnostics.AddError("Machine updated but not restarted",
				fmt.Sprintf("The new configuration of VM %s is saved but takes effect only after it restarts, which failed: %s. "+
					"Start or reboot it with `vmadm start %s` or `vmadm reboot %s`.", id, err, id, id))
		} else {
			resp.Diagnostics.AddError("Unable to update machine", err.Error())
			return
		}
	}

	got, err := r.client.GetMachine(ctx, node, id)
	if err != nil {
		resp.Diagnostics.AddError("Unable to read machine after update", err.Error())
		return
	}
	resp.Diagnostics.Append(plan.applyResult(ctx, node, got)...)
	resp.Diagnostics.Append(resp.State.Set(ctx, &plan)...)
}

// vmadm checks neither name, and writes both unquoted to a file that a zone
// sources as a script.
const hostnameRule = "must be letters, digits and hyphens, in labels of at most 63 characters separated by dots"

// warnNames warns that a changed hostname or dns_domain is saved by vmadm but
// not (or not yet) used by the guest. A VM that is replaced gets both.
func warnNames(plan, state machineModel, resp *resource.ModifyPlanResponse) {
	if len(resp.RequiresReplace) > 0 || !plan.NodeName.Equal(state.NodeName) || !plan.SerialCode.Equal(state.SerialCode) ||
		!plan.Brand.Equal(state.Brand) || !plan.ImageUUID.Equal(state.ImageUUID) || !plan.KernelVersion.Equal(state.KernelVersion) {
		return
	}
	hvm := isHVM(plan.Brand.ValueString())
	const restart = "SmartOS saves the new value, but this change does not restart the VM. "
	if setStr(plan.Hostname, state.Hostname) != nil {
		detail := "SmartOS saves the new hostname, but a zone normally takes its name only when it is created, so this one keeps its " +
			"old name, even after a restart. Rename it inside the zone too, or replace it (with -replace), which destroys its data."
		if hvm {
			detail = restart + "Images that use SmartOS metadata through cloud-init normally apply a new hostname when they next restart; other guests may not."
		}
		resp.Diagnostics.AddAttributeWarning(path.Root("hostname"), "The guest does not use the new hostname yet", detail)
	}
	if setStr(plan.DNSDomain, state.DNSDomain) != nil {
		detail := "A joyent zone uses the dns_domain it was created with, even after a restart: edit /etc/resolv.conf in the zone too."
		switch {
		case hvm:
			detail = restart + "Images that use SmartOS metadata through cloud-init normally apply a new dns_domain when they next restart; other guests may not."
		case plan.Brand.ValueString() == "lx":
			detail = restart + "An lx zone normally applies a new dns_domain when it next restarts."
		}
		resp.Diagnostics.AddAttributeWarning(path.Root("dns_domain"), "The guest does not use the new dns_domain yet", detail)
	}
}

func isHVM(brand string) bool { return brand == "bhyve" || brand == "kvm" }

// ModifyPlan marks max_physical_memory unknown when ram changes, since
// vmadm derives one from the other (for HVMs, ram plus overhead), and plans
// NIC and disk changes in place (see planNICs and planDisks).
func (r *machineResource) ModifyPlan(ctx context.Context, req resource.ModifyPlanRequest, resp *resource.ModifyPlanResponse) {
	if req.Plan.Raw.IsNull() {
		return
	}
	if req.State.Raw.IsNull() {
		var plan machineModel
		resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
		if !resp.Diagnostics.HasError() {
			r.warnNestedHVM(ctx, plan, &resp.Diagnostics)
		}
		return
	}
	var plan, state, config machineModel
	resp.Diagnostics.Append(req.Plan.Get(ctx, &plan)...)
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	resp.Diagnostics.Append(req.Config.Get(ctx, &config)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if !plan.RAM.Equal(state.RAM) && config.MaxPhysicalMemory.IsNull() {
		resp.Diagnostics.Append(resp.Plan.SetAttribute(ctx, path.Root("max_physical_memory"), types.Int64Unknown())...)
	}
	planNICs(ctx, config, state, resp)
	planDisks(ctx, plan, state, resp)
	warnNames(plan, state, resp)
}

// warnNestedHVM warns before creating an HVM on a node that is itself a VM.
// Under nested virtualization most current guests fail to boot: kernels such
// as those of Ubuntu 24.04, Debian 13, Rocky Linux 10 and Oracle Linux 10
// hang before the network comes up, and images booting with uefi (all the
// NoCloud ones, among others) stop in firmware that nested bhyve cannot
// emulate.
// Checks that cannot run only log, never fail.
func (r *machineResource) warnNestedHVM(ctx context.Context, plan machineModel, diags *diag.Diagnostics) {
	brand := plan.Brand.ValueString()
	if r.client == nil || (brand != "bhyve" && brand != "kvm") || plan.NodeName.IsUnknown() {
		return
	}
	node := plan.NodeName.ValueString()
	info, err := r.client.NodeInfo(ctx, node)
	if err != nil {
		tflog.Debug(ctx, "skipping nested virtualization check", map[string]any{"node": node, "error": err.Error()})
		return
	}
	hypervisor := info.Hypervisor()
	if hypervisor == "" {
		return
	}
	guest := "This guest"
	if image := bootImage(ctx, plan); image != "" {
		if name, err := r.client.ImageName(ctx, node, image); err == nil && name != "" {
			guest = "This " + name + " guest"
		}
	}
	diags.AddAttributeWarning(path.Root("brand"), "HVM on a nested SmartOS node",
		fmt.Sprintf("Node %q is itself a virtual machine (%s), so this %s VM runs nested. %s will probably not boot: "+
			"most current images hang before the network comes up (Ubuntu 24.04, Debian 13, Rocky Linux and "+
			"Oracle Linux 10) or, when they boot with uefi, stop in firmware (Alpine, Talos and other NoCloud images), and provisioners "+
			"time out. Only Debian 12 has been seen to boot nested. Bare-metal SmartOS is not affected. Zones, "+
			"including lx zones, are not affected either.", node, hypervisor, brand, guest))
}

// bootImage returns the image on the boot disk of a planned HVM (or on its
// first disk with an image), or "" when it has none or it is not yet known.
func bootImage(ctx context.Context, plan machineModel) string {
	if plan.Disks.IsNull() || plan.Disks.IsUnknown() {
		return ""
	}
	var disks []diskModel
	if d := plan.Disks.ElementsAs(ctx, &disks, false); d.HasError() {
		return ""
	}
	image := ""
	for _, d := range disks {
		if d.ImageUUID.IsNull() || d.ImageUUID.IsUnknown() {
			continue
		}
		if d.Boot.ValueBool() {
			return d.ImageUUID.ValueString()
		}
		if image == "" {
			image = d.ImageUUID.ValueString()
		}
	}
	return image
}

func (r *machineResource) Delete(ctx context.Context, req resource.DeleteRequest, resp *resource.DeleteResponse) {
	var state machineModel
	resp.Diagnostics.Append(req.State.Get(ctx, &state)...)
	if resp.Diagnostics.HasError() {
		return
	}
	node, id, err := parseMachineID(state.ID.ValueString())
	if err != nil {
		resp.Diagnostics.AddError("Invalid machine ID", err.Error())
		return
	}
	if err := r.client.DeleteMachine(ctx, node, id); err != nil {
		resp.Diagnostics.AddError("Unable to delete machine", err.Error())
	}
}

func (r *machineResource) ImportState(ctx context.Context, req resource.ImportStateRequest, resp *resource.ImportStateResponse) {
	node, id, err := parseMachineID(req.ID)
	if err != nil {
		resp.Diagnostics.AddError("Invalid import ID", err.Error())
		return
	}
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("id"), machineID(node, id))...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("node_name"), node)...)
	resp.Diagnostics.Append(resp.State.SetAttribute(ctx, path.Root("uuid"), id)...)
}

// updateFor builds the vmadm update that turns state into plan. Only the
// attributes without RequiresReplace can differ here.
func updateFor(ctx context.Context, plan, state machineModel) (smartos.MachineUpdate, diag.Diagnostics) {
	var u smartos.MachineUpdate
	var diags diag.Diagnostics

	changed := func(p, s interface {
		IsUnknown() bool
		IsNull() bool
	}, equal bool) bool {
		return !p.IsUnknown() && !p.IsNull() && !equal
	}
	if changed(plan.Alias, state.Alias, plan.Alias.Equal(state.Alias)) {
		u.Alias = strPtr(plan.Alias)
	}
	if changed(plan.Autoboot, state.Autoboot, plan.Autoboot.Equal(state.Autoboot)) {
		u.Autoboot = boolPtr(plan.Autoboot)
	}
	if changed(plan.CPUCap, state.CPUCap, plan.CPUCap.Equal(state.CPUCap)) {
		u.CPUCap = int64Ptr(plan.CPUCap)
	}
	u.Hostname = setStr(plan.Hostname, state.Hostname)
	u.DNSDomain = setStr(plan.DNSDomain, state.DNSDomain)
	if changed(plan.MaintainResolvers, state.MaintainResolvers, plan.MaintainResolvers.Equal(state.MaintainResolvers)) {
		u.MaintainResolvers = boolPtr(plan.MaintainResolvers)
	}
	if changed(plan.MaxPhysicalMemory, state.MaxPhysicalMemory, plan.MaxPhysicalMemory.Equal(state.MaxPhysicalMemory)) {
		u.MaxPhysicalMemory = int64Ptr(plan.MaxPhysicalMemory)
	}
	if changed(plan.Quota, state.Quota, plan.Quota.Equal(state.Quota)) {
		u.Quota = int64Ptr(plan.Quota)
	}
	if changed(plan.RAM, state.RAM, plan.RAM.Equal(state.RAM)) {
		u.RAM = int64Ptr(plan.RAM)
	}
	if changed(plan.VCPUs, state.VCPUs, plan.VCPUs.Equal(state.VCPUs)) {
		u.VCPUs = int64Ptr(plan.VCPUs)
	}

	// Optional-only attributes: removing one from the configuration clears
	// the property, with the value vmadm takes for "unset".
	if !plan.BhyveExtraOpts.IsUnknown() && !plan.BhyveExtraOpts.Equal(state.BhyveExtraOpts) {
		u.BhyveExtraOpts = strOr(plan.BhyveExtraOpts, smartos.ClearString)
	}
	if !plan.Bootrom.IsUnknown() && !plan.Bootrom.Equal(state.Bootrom) {
		u.Bootrom = strOr(plan.Bootrom, smartos.DefaultBoot)
	}
	if !plan.FlexibleDiskSize.IsUnknown() && !plan.FlexibleDiskSize.Equal(state.FlexibleDiskSize) {
		u.FlexibleDiskSize = int64Or(plan.FlexibleDiskSize, smartos.ClearNumber)
	}
	if !plan.VNCPort.IsUnknown() && !plan.VNCPort.Equal(state.VNCPort) {
		u.VNCPort = int64Or(plan.VNCPort, smartos.ClearNumber)
	}
	if !plan.VNCPassword.IsUnknown() && !plan.VNCPassword.Equal(state.VNCPassword) {
		u.VNCPassword = strOr(plan.VNCPassword, smartos.ClearString)
	}

	if changed(plan.Resolvers, state.Resolvers, plan.Resolvers.Equal(state.Resolvers)) {
		resolvers := []string{}
		diags.Append(plan.Resolvers.ElementsAs(ctx, &resolvers, false)...)
		u.Resolvers = &resolvers
	}

	if !plan.CustomerMetadata.IsUnknown() && !plan.CustomerMetadata.Equal(state.CustomerMetadata) {
		want, have := map[string]string{}, map[string]string{}
		if !plan.CustomerMetadata.IsNull() {
			diags.Append(plan.CustomerMetadata.ElementsAs(ctx, &want, false)...)
		}
		if !state.CustomerMetadata.IsNull() {
			diags.Append(state.CustomerMetadata.ElementsAs(ctx, &have, false)...)
		}
		for k, v := range want {
			if old, ok := have[k]; !ok || old != v {
				if u.SetCustomerMetadata == nil {
					u.SetCustomerMetadata = map[string]string{}
				}
				u.SetCustomerMetadata[k] = v
			}
		}
		for k := range have {
			if _, ok := want[k]; !ok {
				u.RemoveCustomerMetadata = append(u.RemoveCustomerMetadata, k)
			}
		}
	}
	return u, diags
}
