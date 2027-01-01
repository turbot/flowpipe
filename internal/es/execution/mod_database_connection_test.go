package execution

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/constants"
	"github.com/turbot/flowpipe/internal/flowpipeconfig"
	"github.com/turbot/flowpipe/internal/resources"
	"github.com/turbot/flowpipe/internal/tests/test_init"
	"github.com/turbot/pipe-fittings/v2/cache"
	"github.com/turbot/pipe-fittings/v2/parse"
	"github.com/turbot/pipe-fittings/v2/schema"
	"github.com/turbot/pipe-fittings/v2/workspace"
	"github.com/zclconf/go-cty/cty"
)

// A query step's database, resolved as the planner does it for a pipeline where nothing else uses a connection
func TestQueryStepDatabaseWithModConnection(t *testing.T) {
	test_init.SetAppSpecificConstants()

	const connections = `
connection "sqlite" "mod_db" {
  file_name = "./mod.db"
}
connection "sqlite" "step_db" {
  file_name = "./step.db"
}
connection "aws" "no_string" {
  access_key = "key"
  secret_key = "secret"
}
`

	tests := []struct {
		name         string
		modDatabase  string
		stepDatabase string
		wantDatabase string
		wantError    string
	}{
		{name: "mod connection", modDatabase: `connection.sqlite.mod_db`, wantDatabase: "sqlite://./mod.db"},
		{name: "mod connection string", modDatabase: `"sqlite:./literal.db"`, wantDatabase: "sqlite:./literal.db"},
		{name: "step connection string", modDatabase: `connection.sqlite.mod_db`, stepDatabase: `"sqlite:./own.db"`, wantDatabase: "sqlite:./own.db"},
		{name: "step connection", modDatabase: `connection.sqlite.mod_db`, stepDatabase: `connection.sqlite.step_db`, wantDatabase: "sqlite://./step.db"},
		{name: "mod connection that does not exist", modDatabase: `connection.sqlite.missing`, wantError: "not found in eval context: connection.sqlite.missing"},
		{name: "mod connection with no connection string", modDatabase: `connection.aws.no_string`, wantError: "connection does not support connection string: connection.aws.no_string"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			stepDatabase := ""
			if tc.stepDatabase != "" {
				stepDatabase = "database = " + tc.stepDatabase
			}
			modFile := "mod \"db\" {\n  database = " + tc.modDatabase + "\n}\n" +
				"pipeline \"q\" {\n  step \"query\" \"q\" {\n    sql = \"select 1\"\n    " + stepDatabase + "\n  }\n}\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "mod.fp"), []byte(modFile), 0600))
			require.NoError(t, os.WriteFile(filepath.Join(dir, "connections.fpc"), []byte(connections), 0600))

			fpConfig, errorAndWarning := flowpipeconfig.LoadFlowpipeConfig([]string{dir})
			require.NoError(t, errorAndWarning.Error)
			cache.GetCache().SetWithTTL(constants.FlowpipeConfigCacheKey, fpConfig, time.Minute)
			t.Cleanup(func() { cache.GetCache().Delete(constants.FlowpipeConfigCacheKey) })

			w, errorAndWarning := workspace.Load(context.Background(), dir, workspace.WithPipelingConnections(fpConfig.PipelingConnections))
			require.NoError(t, errorAndWarning.Error)

			pipeline := w.Mod.GetModResources().(*resources.FlowpipeModResources).Pipelines["db.pipeline.q"]
			require.NotNil(t, pipeline)
			step := pipeline.Steps[0]

			// the placeholder connections BuildEvalContext starts every step with
			evalContext := &hcl.EvalContext{Variables: map[string]cty.Value{
				schema.BlockTypeConnection: cty.ObjectVal(parse.BuildTemporaryConnectionMapForEvalContext(fpConfig.PipelingConnections)),
			}}

			evalContext, err := (&Execution{}).AddConnectionsToEvalContext(evalContext, step, pipeline)
			require.NoError(t, err)

			inputs, err := step.GetInputs(evalContext)
			if tc.wantError != "" {
				require.ErrorContains(t, err, tc.wantError)
				return
			}
			require.NoError(t, err)

			database := inputs[schema.AttributeTypeDatabase]
			if pointer, ok := database.(*string); ok {
				database = *pointer
			}
			assert.Equal(t, tc.wantDatabase, database)
		})
	}
}
