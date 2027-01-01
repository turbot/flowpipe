package flowpipeconfig

import (
	"errors"
	"fmt"
	"log/slog"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/hashicorp/hcl/v2"
	"github.com/hashicorp/hcl/v2/gohcl"
	fpparse "github.com/turbot/flowpipe/internal/parse"
	"github.com/turbot/flowpipe/internal/resources"
	filehelpers "github.com/turbot/go-kit/files"
	"github.com/turbot/go-kit/helpers"
	"github.com/turbot/pipe-fittings/v2/app_specific"
	"github.com/turbot/pipe-fittings/v2/app_specific_connection"
	"github.com/turbot/pipe-fittings/v2/connection"
	"github.com/turbot/pipe-fittings/v2/credential"
	"github.com/turbot/pipe-fittings/v2/error_helpers"
	"github.com/turbot/pipe-fittings/v2/filepaths"
	"github.com/turbot/pipe-fittings/v2/funcs"
	"github.com/turbot/pipe-fittings/v2/parse"
	"github.com/turbot/pipe-fittings/v2/perr"
	"github.com/turbot/pipe-fittings/v2/schema"
	"github.com/zclconf/go-cty/cty"
	"github.com/zclconf/go-cty/cty/function"
)

type loadConfigOptions struct {
	include []string
}

func LoadFlowpipeConfig(configPaths []string) (*FlowpipeConfig, error_helpers.ErrorAndWarnings) {
	config, errorsAndWarnings, _ := loadFlowpipeConfig(configPaths)
	return config, errorsAndWarnings
}

// loadFlowpipeConfig also returns the mistakes behind the error, with the file and line each one is at.
func loadFlowpipeConfig(configPaths []string) (config *FlowpipeConfig, errorsAndWarnings error_helpers.ErrorAndWarnings, mistakes hcl.Diagnostics) {
	errorsAndWarnings = error_helpers.NewErrorsAndWarning(nil)

	defer func() {
		if r := recover(); r != nil {
			errorsAndWarnings = error_helpers.NewErrorsAndWarning(helpers.ToError(r))
		}
	}()

	connectionConfigExtensions := []string{app_specific.ConfigExtension}

	include := filehelpers.InclusionsFromExtensions(connectionConfigExtensions)
	loadOptions := &loadConfigOptions{include: include}

	config = NewFlowpipeConfig(configPaths)

	lastErrorLength := 0

	for {

		var diags hcl.Diagnostics
		for i := len(configPaths) - 1; i >= 0; i-- {
			configPath := configPaths[i]
			moreDiags := config.loadFlowpipeConfigBlocks(configPath, loadOptions)
			if len(moreDiags) > 0 {
				diags = append(diags, moreDiags...)
			}
		}

		if len(diags) == 0 {
			break
		}

		if len(diags) > 0 && lastErrorLength == len(diags) {
			return nil, error_helpers.DiagsToErrorsAndWarnings("Failed to load Flowpipe config", diags), diags
		}

		lastErrorLength = len(diags)
	}

	if errorsAndWarnings.Error != nil {
		return config, errorsAndWarnings, nil
	}

	declRange, err := config.importCredentials()
	if err != nil {
		slog.Error("failed to import credentials", "error", err)
		return nil, error_helpers.NewErrorsAndWarning(err), mistakeAt("failed to import credentials, the source cannot be loaded or a name is already used", declRange)
	}

	declRange, err = config.importConnections()
	if err != nil {
		slog.Error("failed to import credentials", "error", err)
		return nil, error_helpers.NewErrorsAndWarning(err), mistakeAt("failed to import connections, the source cannot be loaded or a name is already used", declRange)
	}

	// convert credentials to connections
	declRange, err = config.credentialsToConnection()
	if err != nil {
		slog.Error("failed to convert credentials to connections", "error", err)
		return nil, error_helpers.NewErrorsAndWarning(err), mistakeAt("failed to convert credential to a connection", declRange)
	}

	return config, errorsAndWarnings, nil
}

func mistakeAt(summary string, declRange *hcl.Range) hcl.Diagnostics {
	return hcl.Diagnostics{{Severity: hcl.DiagError, Summary: summary, Subject: declRange}}
}

// inBlock points the diagnostics that carry no position at the block they are about.
func inBlock(diags hcl.Diagnostics, block *hcl.Block) hcl.Diagnostics {
	for _, diag := range diags {
		if diag.Subject == nil {
			diag.Subject = &block.DefRange
		}
	}
	return diags
}

// The diagnostics whose detail only holds names of settings and blocks.
var detailHoldsNamesOnly = []string{"Unsupported argument", "Unsupported block type", "Missing required argument"}

// mistakesError describes mistakes in the config files without showing a value from them: a diagnostic's detail
// can quote one, such as an unquoted password read as a variable name, so it is left out.
func mistakesError(mistakes hcl.Diagnostics) error {
	var lines []string
	for _, diag := range mistakes {
		if diag.Severity != hcl.DiagError {
			continue
		}
		line := diag.Summary
		if slices.Contains(detailHoldsNamesOnly, diag.Summary) {
			line += ": " + diag.Detail
		}
		if diag.Subject != nil {
			line += fmt.Sprintf("\n(%s)", diag.Subject.String())
		}
		if !slices.Contains(lines, line) {
			lines = append(lines, line)
		}
	}
	if len(lines) == 0 {
		return errors.New("unexpected error loading the config files")
	}
	return errors.New(strings.Join(lines, "\n"))
}

// importCredentials returns the position of the import that failed along with its error.
func (f *FlowpipeConfig) importCredentials() (*hcl.Range, error) {
	if len(f.CredentialImports) == 0 {
		return nil, nil
	}

	credentials := map[string]credential.Credential{}
	for _, credentialImport := range f.CredentialImports {
		source := credentialImport.Source
		connectionNames := credentialImport.Connections
		prefix := credentialImport.Prefix

		if credentialImport.Source == nil {
			continue
		}

		imports, err := importCredential(source, connectionNames, prefix)
		if err != nil {
			return &credentialImport.DeclRange, err
		}
		for _, credential := range imports {
			// Return error if the flowpipe already has a creds with same type and name
			if f.Credentials[credential.Name()] != nil || credentials[credential.Name()] != nil {
				return &credentialImport.DeclRange, perr.BadRequestWithMessage(fmt.Sprintf("Credential with name '%s' already exists", credential.Name()))
			}
			credentials[credential.Name()] = credential
		}

	}

	maps.Copy(f.Credentials, credentials)
	return nil, nil
}

// importConnections returns the position of the import that failed along with its error.
func (f *FlowpipeConfig) importConnections() (*hcl.Range, error) {
	if len(f.ConnectionImports) == 0 {
		return nil, nil
	}

	connections := map[string]connection.PipelingConnection{}
	for _, connectionImport := range f.ConnectionImports {
		source := connectionImport.Source
		connectionNames := connectionImport.Connections
		prefix := connectionImport.Prefix

		if connectionImport.Source == nil {
			continue
		}
		// import credentials then convert to connections
		importedCredentials, err := importCredential(source, connectionNames, prefix)
		if err != nil {
			return &connectionImport.DeclRange, err
		}
		for _, cred := range importedCredentials {
			// Return error if the flowpipe already has a connection with same type and name
			if f.PipelingConnections[cred.Name()] != nil || connections[cred.Name()] != nil {
				return &connectionImport.DeclRange, perr.BadRequestWithMessage(fmt.Sprintf("Credential with name '%s' already exists", cred.Name()))
			}

			conn, err := credential.CredentialToConnection(cred)
			if err != nil {
				return &connectionImport.DeclRange, err
			}
			connections[conn.Name()] = conn
		}
	}

	maps.Copy(f.PipelingConnections, connections)
	return nil, nil
}

// convert credentials to connections and add to config, but DO NOT overwrite existing connections
func (f *FlowpipeConfig) credentialsToConnection() (*hcl.Range, error) {
	for _, cred := range f.Credentials {
		if _, exists := f.PipelingConnections[cred.Name()]; !exists {
			if !app_specific_connection.ConnectionTypeSupported(cred.GetCredentialType()) {
				continue
			}

			conn, err := credential.CredentialToConnection(cred)
			if err != nil {
				if strings.Contains(err.Error(), "Invalid connection type") {
					continue
				}
				return &cred.GetHclResourceImpl().DeclRange, err
			}
			f.PipelingConnections[conn.Name()] = conn
		}
	}

	return nil, nil
}

func importCredential(source *string, connectionNames []string, prefix *string) ([]credential.Credential, error) {
	// This can't be encapsulated in CredentialImports due to crucial function the `parse` package
	// it will result in circular dependency
	filePaths, err := parse.ResolveCredentialImportSource(source)
	if err != nil {
		return nil, err
	}

	fileData, diags := loadConfigFileData(filePaths...)
	if diags.HasErrors() {
		slog.Error("loadConfig: failed to load all config files", "error", err)
		return nil, error_helpers.HclDiagsToError("Flowpipe Config", diags)
	}

	body, diags := parse.ParseHclFiles(fileData)
	if diags.HasErrors() {
		return nil, error_helpers.HclDiagsToError("Flowpipe Config", diags)
	}

	// do a partial decode
	content, moreDiags := body.Content(parse.SteampipeConfigBlockSchema)
	if moreDiags.HasErrors() {
		diags = append(diags, moreDiags...)
		return nil, error_helpers.HclDiagsToError("Flowpipe Config", diags)
	}

	var creds []credential.Credential

	for _, block := range content.Blocks {
		if block.Type == schema.BlockTypeConnection {
			connection, moreDiags := parse.DecodeConnection(block)
			diags = append(diags, moreDiags...)
			if moreDiags.HasErrors() {
				continue
			}

			// If the plugin name contains slash('/'), takes the last part of the` name
			connectionType := connection.PluginAlias
			if strings.Contains(connectionType, "/") {
				strParts := strings.Split(connectionType, "/")
				connectionType = strParts[len(strParts)-1]
			}
			// If the plugin name contains @ sign, takes the first part of the name
			if strings.Contains(connectionType, "@") {
				strParts := strings.Split(connectionType, "@")
				connectionType = strParts[0]
			}

			connectionName := block.Labels[0]

			if len(connectionNames) > 0 {
				if !isRequiredConnection(connectionName, connectionNames) {
					continue
				}
			}

			if prefix != nil && *prefix != "" {
				connectionName = fmt.Sprintf("%s%s", *prefix, connectionName)
			}
			credentialShortName := connectionName
			credentialFullName := fmt.Sprintf("%s.%s", connectionType, connectionName)

			// Parse the config string
			configString := []byte(connection.Config)

			// filename and range may not have been passed (for older versions of CLI)
			filename := ""
			startPos := hcl.Pos{}

			body, diags := parse.ParseConfig(configString, filename, startPos)
			if diags.HasErrors() {
				return nil, error_helpers.HclDiagsToError("Flowpipe Config", diags)
			}
			evalCtx := &hcl.EvalContext{
				Variables: make(map[string]cty.Value),
				Functions: make(map[string]function.Function),
			}

			configStruct, err := credential.InstantiateCredentialConfig(connectionType)
			if err != nil {
				return nil, err
			}

			// configStruct will be nil if the credential type is not supported by the Flowpipe.
			// In that case, skip the connection
			if configStruct == nil {
				return nil, nil
			}

			moreDiags = gohcl.DecodeBody(body, evalCtx, configStruct)
			diags = append(diags, moreDiags...)
			if diags.HasErrors() {
				return nil, error_helpers.HclDiagsToError("Flowpipe Config", diags)
			}

			cred := configStruct.GetCredential(credentialFullName, credentialShortName)
			if cred == nil {
				return nil, perr.InternalWithMessage("Failed to get credential")
			}
			creds = append(creds, cred)

		}
	}
	return creds, nil
}

func isRequiredConnection(str string, patterns []string) bool {
	for _, pattern := range patterns {
		match, err := filepath.Match(pattern, str)
		if err != nil {
			slog.Warn("isRequiredConnection: error matching pattern", "pattern", pattern, "error", err)
			continue
		}

		if match {
			return true
		}
	}
	return false
}

func (f *FlowpipeConfig) loadFlowpipeConfigBlocks(configPath string, opts *loadConfigOptions) (result hcl.Diagnostics) {
	// a value a decoder panics on, such as a null title, is a mistake in the block being decoded
	var decoding *hcl.Block
	defer func() {
		if decoding == nil {
			return
		}
		if r := recover(); r != nil {
			result = hcl.Diagnostics{{
				Severity: hcl.DiagError,
				Summary:  "unexpected value in block",
				Detail:   helpers.ToError(r).Error(),
				Subject:  &decoding.DefRange,
			}}
		}
	}()

	configPaths, err := filehelpers.ListFiles(configPath, &filehelpers.ListOptions{
		Flags:   filehelpers.FilesFlat,
		Include: opts.include,
		Exclude: []string{filepaths.WorkspaceLockFileName},
	})

	if err != nil {
		slog.Warn("failed to get config file paths", "error", err)
		return hcl.Diagnostics{
			{
				Severity: hcl.DiagError,
				Summary:  "failed to get config file paths in " + configPath,
				Detail:   err.Error(),
			},
		}
	}

	if len(configPaths) == 0 {
		return hcl.Diagnostics{}
	}

	fileData, diags := loadConfigFileData(configPaths...)
	if diags.HasErrors() {
		slog.Warn("failed to load all config files", "error", err)
		return diags
	}

	body, diags := parse.ParseHclFiles(fileData)
	if diags.HasErrors() {
		return diags
	}

	// do a partial decode
	content, diags := body.Content(parse.FlowpipeConfigBlockSchema)
	if diags.HasErrors() {
		return diags
	}

	// Parse credentials and integration first
	for _, block := range content.Blocks {
		decoding = block
		switch block.Type {
		case schema.BlockTypeCredentialImport:
			credentialImport, moreDiags := parse.DecodeCredentialImport(configPath, block)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode credential import block")
				continue
			}

			f.CredentialImports[credentialImport.GetUnqualifiedName()] = *credentialImport

		case schema.BlockTypeCredential:
			credential, moreDiags := parse.DecodeCredential(configPath, block)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode credential block")
				continue
			}

			f.Credentials[credential.GetUnqualifiedName()] = credential

		case schema.BlockTypeIntegration:
			integration, moreDiags := fpparse.DecodeIntegration(configPath, block)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode integration block")
				continue
			}

			f.Integrations[integration.GetUnqualifiedName()] = integration

		case schema.BlockTypeNotifier:
			evalContext, moreDiags := buildEvalContextWithIntegrationsOnly(configPath, f.Integrations)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				continue
			}

			notifier, moreDiags := fpparse.DecodeNotifier(configPath, block, evalContext)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode notifier block")
				continue
			}

			f.Notifiers[notifier.GetUnqualifiedName()] = notifier
		case schema.BlockTypeConnection:

			conn, moreDiags := parse.DecodePipelingConnection(configPath, block)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode connection block")
				continue
			}

			f.PipelingConnections[conn.Name()] = conn
		case schema.BlockTypeConnectionImport:
			connectionImport, moreDiags := parse.DecodeConnectionImport(configPath, block)
			if len(moreDiags) > 0 {
				diags = append(diags, inBlock(moreDiags, block)...)
				slog.Debug("failed to decode connection import block")
				continue
			}

			f.ConnectionImports[connectionImport.GetUnqualifiedName()] = *connectionImport
		}
	}

	if len(diags) > 0 {
		return diags
	}

	return diags
}

func buildEvalContextWithIntegrationsOnly(configPath string, integrations map[string]resources.Integration) (*hcl.EvalContext, hcl.Diagnostics) {

	diags := hcl.Diagnostics{}
	variables := make(map[string]cty.Value)

	slack := make(map[string]cty.Value)
	email := make(map[string]cty.Value)
	http := make(map[string]cty.Value)
	teams := make(map[string]cty.Value)

	for k, v := range integrations {
		parts := strings.Split(k, ".")
		if len(parts) != 2 {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "invalid integration name",
				Detail:   "integration name must be in the format <type>.<name>",
				Subject:  v.GetDeclRange(),
			})
			continue
		}

		var vars map[string]cty.Value

		switch parts[0] {
		case schema.IntegrationTypeSlack:
			vars = slack
		case schema.IntegrationTypeEmail:
			vars = email
		case schema.IntegrationTypeHttp:
			vars = http
		case schema.IntegrationTypeMsTeams:
			vars = teams
		default:
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "invalid integration type",
				Detail:   "integration type must be one of slack, email, msteams or http",
				Subject:  v.GetDeclRange(),
			})
			continue
		}

		ctyVal, err := v.CtyValue()
		if err != nil {
			diags = append(diags, &hcl.Diagnostic{
				Severity: hcl.DiagError,
				Summary:  "failed to convert integration to its cty value",
				Detail:   err.Error(),
				Subject:  v.GetDeclRange(),
			})
		}
		vars[parts[1]] = ctyVal
	}
	if len(diags) > 0 {
		return nil, diags
	}

	integrationVariables := make(map[string]cty.Value)
	if len(slack) > 0 {
		integrationVariables[schema.IntegrationTypeSlack] = cty.ObjectVal(slack)
	}
	if len(email) > 0 {
		integrationVariables[schema.IntegrationTypeEmail] = cty.ObjectVal(email)
	}
	if len(http) > 0 {
		integrationVariables[schema.IntegrationTypeHttp] = cty.ObjectVal(http)
	}
	if len(teams) > 0 {
		integrationVariables[schema.IntegrationTypeMsTeams] = cty.ObjectVal(teams)
	}

	variables["integration"] = cty.ObjectVal(integrationVariables)

	return &hcl.EvalContext{
		Functions: funcs.ContextFunctions(configPath),
		Variables: variables,
	}, diags
}

// loadConfigFileData reads config files, failing on one that cannot be read. The library only warns, which
// would load the rest of the configuration without that file.
func loadConfigFileData(paths ...string) (map[string][]byte, hcl.Diagnostics) {
	fileData, diags := parse.LoadFileData(paths...)
	for _, diag := range diags {
		diag.Severity = hcl.DiagError
	}
	return fileData, diags
}
