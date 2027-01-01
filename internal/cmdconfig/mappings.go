package cmdconfig

import (
	localconstants "github.com/turbot/flowpipe/internal/constants"
	serviceconfig "github.com/turbot/flowpipe/internal/service/config"
	"github.com/turbot/pipe-fittings/v2/app_specific"
	"github.com/turbot/pipe-fittings/v2/cmdconfig"
	"github.com/turbot/pipe-fittings/v2/constants"
)

// global config defaults
func configDefaults() map[string]any {
	return map[string]any{
		constants.ArgMemoryMaxMb: 1024,
		constants.ArgTelemetry:   constants.TelemetryInfo,
		constants.ArgUpdateCheck: true,
		constants.ArgInstallDir:  app_specific.DefaultInstallDir,
	}
}

// command specific config defaults (keyed by comand name)
func cmdSpecificDefaults() map[string]map[string]any {
	return map[string]map[string]any{
		"server": serviceconfig.ConfigDefaults,
	}
}

// environment variable mappings for directory paths which must be set as part of the viper bootstrap process
func dirEnvMappings() map[string]cmdconfig.EnvMapping {
	return map[string]cmdconfig.EnvMapping{
		app_specific.EnvConfigPath:  {ConfigVar: []string{constants.ArgConfigPath}, VarType: cmdconfig.EnvVarTypeString},
		app_specific.EnvModLocation: {ConfigVar: []string{constants.ArgModLocation}, VarType: cmdconfig.EnvVarTypeString},
	}
}

// NOTE: EnvWorkspaceProfile has already been set as a viper default as we have already loaded workspace profiles
// (EnvConfigPath has already been set at same time but we set it again to make sure it has the correct precedence)

// a map of known environment variables to map to viper keys - these are set as part of LoadGlobalConfig
func envMappings() map[string]cmdconfig.EnvMapping {
	return map[string]cmdconfig.EnvMapping{
		app_specific.EnvConfigPath:           {ConfigVar: []string{constants.ArgConfigPath}, VarType: cmdconfig.EnvVarTypeString},
		app_specific.EnvModLocation:          {ConfigVar: []string{constants.ArgModLocation}, VarType: cmdconfig.EnvVarTypeString},
		app_specific.EnvMemoryMaxMb:          {ConfigVar: []string{constants.ArgMemoryMaxMb}, VarType: cmdconfig.EnvVarTypeInt},
		app_specific.EnvTelemetry:            {ConfigVar: []string{constants.ArgTelemetry}, VarType: cmdconfig.EnvVarTypeInt},
		app_specific.EnvUpdateCheck:          {ConfigVar: []string{constants.ArgUpdateCheck}, VarType: cmdconfig.EnvVarTypeBool},
		app_specific.EnvLogLevel:             {ConfigVar: []string{constants.ArgLogLevel}, VarType: cmdconfig.EnvVarTypeString},
		"FLOWPIPE_MAX_CONCURRENCY_HTTP":      {ConfigVar: []string{constants.ArgMaxConcurrencyHttp}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_MAX_CONCURRENCY_QUERY":     {ConfigVar: []string{constants.ArgMaxConcurrencyQuery}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_MAX_CONCURRENCY_CONTAINER": {ConfigVar: []string{constants.ArgMaxConcurrencyContainer}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_MAX_CONCURRENCY_FUNCTION":  {ConfigVar: []string{constants.ArgMaxConcurrencyFunction}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_PROCESS_RETENTION":         {ConfigVar: []string{constants.ArgProcessRetention}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_LISTEN":                    {ConfigVar: []string{constants.ArgListen}, VarType: cmdconfig.EnvVarTypeString},
		"FLOWPIPE_PORT":                      {ConfigVar: []string{constants.ArgPort}, VarType: cmdconfig.EnvVarTypeInt},
		"FLOWPIPE_ALLOWED_HOSTS":             {ConfigVar: []string{localconstants.ArgAllowedHosts}, VarType: cmdconfig.EnvVarTypeString},
		"FLOWPIPE_BASE_URL":                  {ConfigVar: []string{constants.ArgBaseUrl}, VarType: cmdconfig.EnvVarTypeString},
	}
}
