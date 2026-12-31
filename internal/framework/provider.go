// SPDX-License-Identifier: MPL-2.0

package framework

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/ephemeral"
	"github.com/hashicorp/terraform-plugin-framework/list"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	"github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
	"github.com/hashicorp/terraform-plugin-framework/types"

	"github.com/port-experimental/port_labs_tf_provider/internal/client"
	"github.com/port-experimental/port_labs_tf_provider/internal/portclient"
	"github.com/port-experimental/port_labs_tf_provider/internal/providermeta"
)

var (
	_ provider.Provider                  = (*PortProvider)(nil)
	_ provider.ProviderWithListResources = (*PortProvider)(nil)
)

const defaultBaseURL = "https://api.port.io"

// PortProvider is the Port Terraform provider.
type PortProvider struct {
	version string
}

type providerModel struct {
	ClientID     types.String `tfsdk:"client_id"`
	ClientSecret types.String `tfsdk:"client_secret"`
	BaseURL      types.String `tfsdk:"base_url"`
	Token        types.String `tfsdk:"token"`
}

// New returns a provider factory.
func New(version string) func() provider.Provider {
	return func() provider.Provider {
		return &PortProvider{version: version}
	}
}

func (p *PortProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = "port"
	resp.Version = p.version
}

func (p *PortProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	resp.Schema = schema.Schema{
		MarkdownDescription: "Interact with the Port API (https://api.port.io). Credentials via arguments or PORT_CLIENT_ID / PORT_CLIENT_SECRET / PORT_BASE_URL / PORT_TOKEN.",
		Attributes: map[string]schema.Attribute{
			"client_id": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Port API client ID. Falls back to PORT_CLIENT_ID.",
			},
			"client_secret": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "Port API client secret. Falls back to PORT_CLIENT_SECRET.",
			},
			"base_url": schema.StringAttribute{
				Optional:            true,
				MarkdownDescription: "Port API base URL. Default https://api.port.io. Falls back to PORT_BASE_URL.",
			},
			"token": schema.StringAttribute{
				Optional:            true,
				Sensitive:           true,
				MarkdownDescription: "Pre-issued Port API bearer token. When set, client_id/client_secret must not be set. Falls back to PORT_TOKEN.",
			},
		},
	}
}

func (p *PortProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var cfg providerModel
	resp.Diagnostics.Append(req.Config.Get(ctx, &cfg)...)
	if resp.Diagnostics.HasError() {
		return
	}

	clientID := os.Getenv("PORT_CLIENT_ID")
	if !cfg.ClientID.IsNull() && !cfg.ClientID.IsUnknown() {
		clientID = cfg.ClientID.ValueString()
	}
	clientSecret := os.Getenv("PORT_CLIENT_SECRET")
	if !cfg.ClientSecret.IsNull() && !cfg.ClientSecret.IsUnknown() {
		clientSecret = cfg.ClientSecret.ValueString()
	}
	baseURL := os.Getenv("PORT_BASE_URL")
	if !cfg.BaseURL.IsNull() && !cfg.BaseURL.IsUnknown() {
		baseURL = cfg.BaseURL.ValueString()
	}
	if baseURL == "" {
		baseURL = defaultBaseURL
	}
	token := os.Getenv("PORT_TOKEN")
	if !cfg.Token.IsNull() && !cfg.Token.IsUnknown() {
		token = cfg.Token.ValueString()
	}

	hasToken := token != ""
	hasClientCreds := clientID != "" && clientSecret != ""
	if hasToken && (clientID != "" || clientSecret != "") {
		resp.Diagnostics.AddError(
			"Conflicting provider authentication",
			"Set either token or both client_id and client_secret, not both.",
		)
		return
	}

	// Allow configure without credentials for terraform validate / unit tests;
	// resource ops will fail clearly if clients are nil.
	if !hasToken && !hasClientCreds {
		return
	}

	meta := &providermeta.Meta{
		PortClient: portclient.NewClient(baseURL, clientID, clientSecret, token),
	}

	if hasClientCreds {
		blueprintClient, err := client.New(client.Config{
			BaseURL:      baseURL,
			ClientID:     clientID,
			ClientSecret: clientSecret,
		})
		if err != nil {
			resp.Diagnostics.AddError("Invalid provider configuration", err.Error())
			return
		}
		meta.BlueprintClient = blueprintClient
	}

	// Every construct gets the same configured client, so a list resource (terraform query) and an
	// ephemeral resource honour the provider block exactly like resources and data sources.
	resp.DataSourceData = meta
	resp.ResourceData = meta
	resp.ListResourceData = meta
	resp.EphemeralResourceData = meta
}

func (p *PortProvider) Resources(_ context.Context) []func() resource.Resource {
	return ResourceFactories() // self-registered from each resource file (registry.go)
}

func (p *PortProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	return DataSourceFactories() // self-registered from each data source file (registry.go)
}

func (p *PortProvider) ListResources(_ context.Context) []func() list.ListResource {
	return ListResourceFactories() // self-registered from each list resource's file (registry.go)
}

func (p *PortProvider) EphemeralResources(_ context.Context) []func() ephemeral.EphemeralResource {
	return nil
}
