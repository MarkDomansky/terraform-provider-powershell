package scriptprovider

import (
	"context"
	"os"

	"github.com/hashicorp/terraform-plugin-framework/datasource"
	"github.com/hashicorp/terraform-plugin-framework/diag"
	"github.com/hashicorp/terraform-plugin-framework/path"
	"github.com/hashicorp/terraform-plugin-framework/provider"
	pschema "github.com/hashicorp/terraform-plugin-framework/provider/schema"
	"github.com/hashicorp/terraform-plugin-framework/resource"
)

// Compile-time interface assertions for the definition-based provider.
var (
	_ provider.Provider                   = &definitionProvider{}
	_ provider.ProviderWithValidateConfig = &definitionProvider{}
	_ ShutdownProvider                    = &definitionProvider{}
)

// definitionProvider serves a derived provider from a loaded providerDefinition.
// It reuses the engine bootstrap (sidecar, remote sessions, startup/shutdown
// scripts) and registers one dynamic resource / data source per definition.
type definitionProvider struct {
	def       *providerDefinition
	psManager *PSManager // nil until Configure runs
}

// Metadata reports the derived provider's type name (from settings.tfps.json) and
// version. The type name prefixes every resource, e.g. "<name>_<resource>".
func (p *definitionProvider) Metadata(_ context.Context, _ provider.MetadataRequest, resp *provider.MetadataResponse) {
	resp.TypeName = p.def.settings.Name
	resp.Version = p.def.version
}

// Schema is the engine's built-in provider attributes plus the definition's
// custom attributes (collisions were rejected at load time).
func (p *definitionProvider) Schema(_ context.Context, _ provider.SchemaRequest, resp *provider.SchemaResponse) {
	attrs := builtinProviderAttributes()
	for name, a := range p.def.customAttrs {
		attrs[name] = a
	}
	description := "PowerShell-script-backed provider built on the terraform-provider-powershell engine."
	if p.def.providerManifest != nil && p.def.providerManifest.Description != "" {
		description = p.def.providerManifest.Description
	}
	resp.Schema = pschema.Schema{
		Description: description,
		Attributes:  attrs,
	}
}

// decodeBuiltinModel reads the engine's built-in provider attributes one at a
// time. A derived provider's schema is a superset of PowerShellProviderModel,
// so a whole-config Get into the struct would fail on the custom attributes.
// Built-ins named in overridden were redeclared by the provider manifest: the
// schema slot now holds the derived provider's attribute (possibly a different
// type), so they are left null here and reach scripts only via .Config.
func decodeBuiltinModel(ctx context.Context, cfg attrGetter, model *PowerShellProviderModel, overridden map[string]bool) diag.Diagnostics {
	targets := []struct {
		name   string
		target interface{}
	}{
		{"startup_script", &model.StartupScript},
		{"shutdown_script", &model.ShutdownScript},
		{"timeout", &model.Timeout},
		{"server", &model.Server},
		{"username", &model.Username},
		{"password", &model.Password},
		{"certificate_thumbprint", &model.CertificateThumbprint},
		{"certificate_path", &model.CertificatePath},
		{"certificate_password", &model.CertificatePassword},
		{"provider_data", &model.ProviderData},
		{"sensitive_provider_data", &model.SensitiveProviderData},
		{"session_type", &model.SessionType},
		{"session_host", &model.SessionHost},
		{"session_port", &model.SessionPort},
		{"session_username", &model.SessionUsername},
		{"session_password", &model.SessionPassword},
		{"session_use_ssl", &model.SessionUseSSL},
		{"session_authentication", &model.SessionAuthentication},
		{"session_certificate_thumbprint", &model.SessionCertificateThumbprint},
		{"session_configuration_name", &model.SessionConfigurationName},
		{"session_key_file", &model.SessionKeyFile},
		{"session_vm_name", &model.SessionVMName},
		{"session_vm_id", &model.SessionVMId},
	}
	var diags diag.Diagnostics
	for _, t := range targets {
		if overridden[t.name] {
			continue
		}
		diags.Append(cfg.GetAttribute(ctx, path.Root(t.name), t.target)...)
	}
	return diags
}

// ValidateConfig applies the engine's cross-attribute session rules; the
// framework validates the custom attributes from their schema declarations.
func (p *definitionProvider) ValidateConfig(ctx context.Context, req provider.ValidateConfigRequest, resp *provider.ValidateConfigResponse) {
	var model PowerShellProviderModel
	resp.Diagnostics.Append(decodeBuiltinModel(ctx, req.Config, &model, p.def.overriddenBuiltins)...)
	if resp.Diagnostics.HasError() {
		return
	}
	validateSessionConfig(model, &resp.Diagnostics)
}

// Configure bootstraps the engine exactly like the generic provider, with two
// additions: the definition's custom attributes are decoded and delivered to
// scripts as $global:ProviderData.Config, and the definition's startup.ps1 /
// shutdown.ps1 wrap the practitioner's startup_script / shutdown_script.
func (p *definitionProvider) Configure(ctx context.Context, req provider.ConfigureRequest, resp *provider.ConfigureResponse) {
	var model PowerShellProviderModel
	resp.Diagnostics.Append(decodeBuiltinModel(ctx, req.Config, &model, p.def.overriddenBuiltins)...)
	if resp.Diagnostics.HasError() {
		return
	}
	applyEnvFallbacks(&model, p.def.overriddenBuiltins)

	var extra map[string]interface{}
	if p.def.providerManifest != nil {
		var diags diag.Diagnostics
		extra, diags = inputDataFromConfig(ctx, p.def.providerManifest, req.Config)
		resp.Diagnostics.Append(diags...)
		if resp.Diagnostics.HasError() {
			return
		}
		// Environment fallbacks for custom string attributes declaring "env",
		// mirroring the engine's built-in password fallbacks.
		for name, spec := range p.def.providerManifest.Attributes {
			if spec.Env == "" {
				continue
			}
			if _, set := extra[name]; set {
				continue
			}
			if v := os.Getenv(spec.Env); v != "" {
				extra[name] = v
			}
		}
	}

	psManager := configureEngine(ctx, model, extra, p.def.startupScript, p.def.shutdownScript, &resp.Diagnostics)
	if resp.Diagnostics.HasError() {
		return
	}
	p.psManager = psManager

	resp.DataSourceData = p
	resp.ResourceData = p
}

// Resources registers one dynamic resource per provider/resources/<name> folder.
func (p *definitionProvider) Resources(_ context.Context) []func() resource.Resource {
	out := make([]func() resource.Resource, 0, len(p.def.resources))
	for _, rd := range p.def.resources {
		out = append(out, newDynamicResource(rd))
	}
	return out
}

// DataSources registers one dynamic data source per provider/data-sources/<name>.
func (p *definitionProvider) DataSources(_ context.Context) []func() datasource.DataSource {
	out := make([]func() datasource.DataSource, 0, len(p.def.dataSources))
	for _, dd := range p.def.dataSources {
		out = append(out, newDynamicDataSource(dd))
	}
	return out
}

// Shutdown runs the registered shutdown scripts (practitioner's first, then
// the definition's) and stops the sidecar. Safe to call multiple times.
func (p *definitionProvider) Shutdown(_ context.Context) error {
	if p.psManager == nil {
		return nil
	}
	return p.psManager.Close()
}
