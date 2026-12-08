// Package provider implements the smartos provider with the Terraform plugin
// framework. It uses only features that both Terraform and OpenTofu support:
// protocol 6, resources, data sources and import by ID.
package provider

import (
	"context"
	"os"
	"path/filepath"
	"strconv"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/kilt88/terraform-provider-smartos/internal/smartos"
)

// RunnerFactory builds the Runner the provider uses. Tests replace it to
// avoid SSH.
type RunnerFactory func(smartos.SSHConfig) (smartos.Runner, error)

func sshRunnerFactory(cfg smartos.SSHConfig) (smartos.Runner, error) {
	return smartos.NewSSHRunner(cfg)
}

var _ provider.Provider = &smartosProvider{}

type smartosProvider struct {
	version   string
	newRunner RunnerFactory
}

// New returns a provider factory that connects over SSH.
func New(version string) func() provider.Provider {
	return NewWithRunner(version, sshRunnerFactory)
}

// NewWithRunner returns a provider factory that uses newRunner.
func NewWithRunner(version string, newRunner RunnerFactory) func() provider.Provider {
	return func() provider.Provider {
		return &smartosProvider{version: version, newRunner: newRunner}
	}
}

type providerModel struct {
	Hosts                 types.Map    `tfsdk:"hosts"`
	User                  types.String `tfsdk:"user"`
	Port                  types.Int64  `tfsdk:"port"`
	Password              types.String `tfsdk:"password"`
	PrivateKey            types.String `tfsdk:"private_key"`
	KnownHostsFile        types.String `tfsdk:"known_hosts_file"`
	InsecureIgnoreHostKey types.Bool   `tfsdk:"insecure_ignore_host_key"`
}

func (p *smartosProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "smartos"
	resp.Version = p.version
}

func (p *smartosProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		Description: "Manages SmartOS zones and VMs by running vmadm and imgadm over SSH in each node's global zone.",
		Attributes: map[string]schema.Attribute{
			"hosts": schema.MapAttribute{
				ElementType: types.StringType,
				Required:    true,
				Description: "Global zones to manage, keyed by node name. Each value is \"host\" or \"host:port\". Resources pick a node with node_name.",
			},
			"user": schema.StringAttribute{
				Optional:    true,
				Description: "SSH user. Defaults to $SMARTOS_USER, then \"root\".",
			},
			"port": schema.Int64Attribute{
				Optional:    true,
				Description: "SSH port for hosts that do not name one. Defaults to $SMARTOS_PORT, then 22.",
			},
			"password": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "SSH password. Defaults to $SMARTOS_PASSWORD.",
			},
			"private_key": schema.StringAttribute{
				Optional:    true,
				Sensitive:   true,
				Description: "Unencrypted SSH private key in PEM or OpenSSH format, e.g. file(\"~/.ssh/id_ed25519\"). Defaults to $SMARTOS_PRIVATE_KEY. An ssh-agent at $SSH_AUTH_SOCK is also used when present.",
			},
			"known_hosts_file": schema.StringAttribute{
				Optional:    true,
				Description: "known_hosts file used to verify host keys. Defaults to $SMARTOS_KNOWN_HOSTS_FILE, then ~/.ssh/known_hosts.",
			},
			"insecure_ignore_host_key": schema.BoolAttribute{
				Optional:    true,
				Description: "Skip host key verification. Only for disposable test hosts. Defaults to false.",
			},
		},
	}
}

func stringOr(v types.String, env, def string) string {
	if !v.IsNull() && !v.IsUnknown() {
		return v.ValueString()
	}
	if e := os.Getenv(env); e != "" {
		return e
	}
	return def
}

func (p *smartosProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}
	if cfg.Hosts.IsUnknown() {
		resp.Diagnostics.AddAttributeError(path.Root("hosts"), "Unknown hosts",
			"The provider's hosts are not known until apply. Set them from values known at plan time.")
		return
	}

	hosts := map[string]string{}
	resp.Diagnostics.Append(cfg.Hosts.ElementsAs(ctx, &hosts, false)...)
	if resp.Diagnostics.HasError() {
		return
	}

	port := 22
	if !cfg.Port.IsNull() && !cfg.Port.IsUnknown() {
		port = int(cfg.Port.ValueInt64())
	} else if e := os.Getenv("SMARTOS_PORT"); e != "" {
		n, err := strconv.Atoi(e)
		if err != nil {
			resp.Diagnostics.AddError("Invalid SMARTOS_PORT", err.Error())
			return
		}
		port = n
	}

	knownHosts := stringOr(cfg.KnownHostsFile, "SMARTOS_KNOWN_HOSTS_FILE", "")
	if knownHosts == "" {
		if home, err := os.UserHomeDir(); err == nil {
			knownHosts = filepath.Join(home, ".ssh", "known_hosts")
		}
	}

	runner, err := p.newRunner(smartos.SSHConfig{
		Hosts:                 hosts,
		Port:                  port,
		User:                  stringOr(cfg.User, "SMARTOS_USER", "root"),
		Password:              stringOr(cfg.Password, "SMARTOS_PASSWORD", ""),
		PrivateKey:            stringOr(cfg.PrivateKey, "SMARTOS_PRIVATE_KEY", ""),
		AgentSocket:           os.Getenv("SSH_AUTH_SOCK"),
		KnownHostsFile:        knownHosts,
		InsecureIgnoreHostKey: cfg.InsecureIgnoreHostKey.ValueBool(),
	})
	if err != nil {
		resp.Diagnostics.AddError("Unable to configure the SmartOS provider", err.Error())
		return
	}

	client := &smartos.Client{Runner: runner}
	resp.DataSourceData = client
	resp.ResourceData = client
}

func (p *smartosProvider) Resources(_ context.Context) []func() resource.Resource {
	return []func() resource.Resource{
		NewMachineResource,
	}
}

func (p *smartosProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return []func() datasource.DataSource{
		NewImageDataSource,
	}
}
