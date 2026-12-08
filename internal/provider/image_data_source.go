package provider

import (
	"context"
	"errors"
	"fmt"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/datasource/schema"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

var (
	_ datasource.DataSource              = &imageDataSource{}
	_ datasource.DataSourceWithConfigure = &imageDataSource{}
)

// NewImageDataSource returns the smartos_image data source.
func NewImageDataSource() datasource.DataSource {
	return &imageDataSource{}
}

type imageDataSource struct {
	client *smartos.Client
}

type imageModel struct {
	ID       types.String `tfsdk:"id"`
	Name     types.String `tfsdk:"name"`
	Version  types.String `tfsdk:"version"`
	NodeName types.String `tfsdk:"node_name"`
}

func (d *imageDataSource) Metadata(_ context.Context, req datasource.MetadataRequest, resp *datasource.MetadataResponse) {
	resp.TypeName = req.ProviderTypeName + "_image"
}

func (d *imageDataSource) Schema(_ context.Context, _ datasource.SchemaRequest, resp *datasource.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Looks up an image by name and version among the images installed on a node, then among those its image sources offer. " +
			"It does not import the image: smartos_machine does that when it is created.",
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
				Required:    true,
				Description: "Image version, e.g. 24.4.1.",
			},
			"node_name": schema.StringAttribute{
				Required:    true,
				Description: "Node to look on: a key of the provider's hosts.",
			},
		},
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

	img, err := d.client.FindImage(ctx, cfg.NodeName.ValueString(), cfg.Name.ValueString(), cfg.Version.ValueString())
	if errors.Is(err, smartos.ErrNotFound) {
		resp.Diagnostics.AddError("Image not found",
			fmt.Sprintf("No image %s@%s is installed on node %q or offered by its image sources.",
				cfg.Name.ValueString(), cfg.Version.ValueString(), cfg.NodeName.ValueString()))
		return
	}
	if err != nil {
		resp.Diagnostics.AddError("Unable to look up image", err.Error())
		return
	}

	cfg.ID = types.StringValue(img.UUID)
	resp.Diagnostics.Append(resp.State.Set(ctx, &cfg)...)
}
