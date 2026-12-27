package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework-validators/stringvalidator"
	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/schema/validator"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

var (
	_ datasource.DataSource                   = &imageDataSource{}
	_ datasource.DataSourceWithConfigure      = &imageDataSource{}
	_ datasource.DataSourceWithValidateConfig = &imageDataSource{}
)

// imageTypes are the manifest types imgadm(8) knows.
var imageTypes = []string{"zone-dataset", "lx-dataset", "zvol", "docker", "lxd", "other"}

// NewImageDataSource returns the smartos_image data source.
func NewImageDataSource() datasource.DataSource {
	return &imageDataSource{}
}

type imageDataSource struct {
	client *smartos.Client
}

type imageModel struct {
	ID          types.String `tfsdk:"id"`
	Name        types.String `tfsdk:"name"`
	Version     types.String `tfsdk:"version"`
	MostRecent  types.Bool   `tfsdk:"most_recent"`
	Type        types.String `tfsdk:"type"`
	PublishedAt types.String `tfsdk:"published_at"`
	NodeName    types.String `tfsdk:"node_name"`
}

func (d *imageDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_image"
}

func (d *imageDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks up an image by name, and either an exact version or the most recently published one, among the images " +
			"installed on a node and those its image sources offer. " +
			"It does not import the image: smartos_machine does that when it is created.",
		MarkdownDescription: "Looks up an image by name, and either an exact `version` or the most recently published one " +
			"(`most_recent`), among the images installed on a node and those its image sources offer. " +
			"It does not import the image: `smartos_machine` does that when it is created.",
		Attributes: map[string]schema.Attribute{
			"id": schema.StringAttribute{
				Computed:    true,
				Description: "The image's UUID.",
			},
			"name": schema.StringAttribute{
				Required:    true,
				Description: "Image name, e.g. base-64-lts.",
			},
			"version": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Image version, e.g. 24.4.1. Set this or most_recent. " +
					"With most_recent, it is the version found.",
			},
			"most_recent": schema.BoolAttribute{
				Optional: true,
				Description: "Use the most recently published image with this name (by published_at), " +
					"installed or offered by the node's image sources, instead of an exact version. " +
					"The lookup then always asks the image sources, so they must be reachable.",
			},
			"type": schema.StringAttribute{
				Optional: true,
				Computed: true,
				Description: "Image type: zone-dataset (joyent and joyent-minimal zones), lx-dataset (lx zones) or " +
					"zvol (bhyve and kvm). Some names, such as debian-12, have images of several types; set type for those, " +
					"or the lookup fails. Otherwise it is the type found.",
				Validators: []validator.String{stringvalidator.OneOf(imageTypes...)},
			},
			"published_at": schema.StringAttribute{
				Computed:    true,
				Description: "When the image was published (RFC 3339), if its manifest says.",
			},
			"node_name": schema.StringAttribute{
				Required:    true,
				Description: "Node to look on: a key of the provider's hosts.",
			},
		},
	}
}

func (d *imageDataSource) ValidateConfig(ctx context.Context, req datasource.ValidateConfigRequest, resp *datasource.ValidateConfigResponse) {
	var cfg imageModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() || cfg.Version.IsUnknown() || cfg.MostRecent.IsUnknown() {
		return
	}
	switch {
	case cfg.MostRecent.ValueBool() && !cfg.Version.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("most_recent"), "Conflicting image selection",
			"Set either version or most_recent = true, not both.")
	case !cfg.MostRecent.ValueBool() && cfg.Version.IsNull():
		resp.Diagnostics.AddAttributeError(path.Root("version"), "Missing image version",
			"Set version, or most_recent = true to use the most recently published image.")
	}
}

func (d *imageDataSource) Configure(_ context.Context, req datasource.ConfigureRequest, resp *datasource.ConfigureResponse) {
	if req.ProviderData == nil {
		return
	}
	client, ok := req.ProviderData.(*smartos.Client)
	if !ok {
		resp.Diagnostics.AddError("Unexpected provider data", fmt.Sprintf("got %T", req.ProviderData))
		return
	}
	d.client = client
}

func (d *imageDataSource) Read(ctx context.Context, req datasource.ReadRequest, resp *datasource.ReadResponse) {
	var cfg imageModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	q := smartos.ImageQuery{
		Name:       cfg.Name.ValueString(),
		Version:    cfg.Version.ValueString(),
		Type:       cfg.Type.ValueString(),
		MostRecent: cfg.MostRecent.ValueBool(),
	}
	img, err := d.client.FindImage(ctx, cfg.NodeName.ValueString(), q)
	if errors.Is(err, smartos.ErrNotFound) {
		what := q.Name + "@" + q.Version
		if q.MostRecent {
			what = q.Name
		}
		if q.Type != "" {
			what += " of type " + q.Type
		}
		resp.Diagnostics.AddError("Image not found",
			fmt.Sprintf("No image %s is installed on node %q or offered by its image sources.", what, cfg.NodeName.ValueString()))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to look up image", err.Error())
		return
	}

	cfg.ID = types.StringValue(img.UUID)
	cfg.Version = types.StringValue(img.Version)
	cfg.Type = optString(img.Type)
	cfg.PublishedAt = optString(img.PublishedAt)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}

// optString is null for "", for manifest fields an image may not have.
func optString(s string) types.String {
	if s == "" {
		return types.StringNull()
	}
	return types.StringValue(s)
}
