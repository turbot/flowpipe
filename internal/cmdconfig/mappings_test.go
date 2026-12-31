package cmdconfig

import (
	"testing"

	localconstants "github.com/turbot/flowpipe/internal/constants"
	pfcmdconfig "github.com/turbot/pipe-fittings/v2/cmdconfig"
	"github.com/turbot/pipe-fittings/v2/constants"
)

func TestEnvMappingsServer(t *testing.T) {
	tests := map[string]struct {
		key     string
		varType pfcmdconfig.EnvVarType
	}{
		"FLOWPIPE_LISTEN":        {constants.ArgListen, pfcmdconfig.EnvVarTypeString},
		"FLOWPIPE_PORT":          {constants.ArgPort, pfcmdconfig.EnvVarTypeInt},
		"FLOWPIPE_ALLOWED_HOSTS": {localconstants.ArgAllowedHosts, pfcmdconfig.EnvVarTypeString},
	}
	mappings := envMappings()
	for env, want := range tests {
		got, ok := mappings[env]
		if !ok {
			t.Errorf("%s is not mapped", env)
			continue
		}
		if len(got.ConfigVar) != 1 || got.ConfigVar[0] != want.key || got.VarType != want.varType {
			t.Errorf("%s maps to %v (%v), want [%s] (%v)", env, got.ConfigVar, got.VarType, want.key, want.varType)
		}
	}
}
