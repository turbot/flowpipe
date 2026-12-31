package pipeline

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"testing"

	"github.com/hashicorp/hcl/v2"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/resources"
	"github.com/turbot/flowpipe/internal/tests/test_init"
	"github.com/turbot/pipe-fittings/v2/connection"
	"github.com/turbot/pipe-fittings/v2/schema"
	"github.com/turbot/pipe-fittings/v2/workspace"
	"github.com/zclconf/go-cty/cty"
)

// A query step or trigger takes a connection string, so whatever the mod names as its database (and whatever
// the step or trigger names itself) must reach it as that string.
func TestQueryDatabase(t *testing.T) {
	test_init.SetAppSpecificConstants()

	sqliteString := "sqlite:./own.db"
	postgres := &connection.PostgresConnection{
		ConnectionImpl:   connection.NewConnectionImpl("postgres", "other", hcl.Range{}),
		ConnectionString: &sqliteString,
	}

	tests := []struct {
		name            string
		modDatabase     string
		queryDatabase   string
		wantDatabase    string
		wantModDependOn []string
	}{
		{name: "mod connection string", modDatabase: `database = "sqlite:./mod.db"`, wantDatabase: "sqlite:./mod.db"},
		{name: "mod connection", modDatabase: `database = connection.postgres.other`, wantDatabase: sqliteString, wantModDependOn: []string{"postgres.other"}},
		{name: "mod Pipes workspace connection string", modDatabase: `database = "postgresql://u:p@acme-ws.usea1.db.pipes.turbot.com:9193/abc"`, wantDatabase: "postgresql://u:p@acme-ws.usea1.db.pipes.turbot.com:9193/abc"},
		{name: "no mod database", wantDatabase: "postgres://steampipe@127.0.0.1:9193/steampipe"},
		{name: "own connection string", modDatabase: `database = "sqlite:./mod.db"`, queryDatabase: `database = "sqlite:./own.db"`, wantDatabase: sqliteString},
		{name: "own connection", modDatabase: `database = "sqlite:./mod.db"`, queryDatabase: `database = connection.postgres.other`, wantDatabase: sqliteString},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			modFile := "mod \"db\" {\n " + tc.modDatabase + "\n}\n" +
				"pipeline \"q\" {\n step \"query\" \"q\" {\n  sql = \"select 1\"\n  " + tc.queryDatabase + "\n }\n}\n" +
				"trigger \"query\" \"q\" {\n sql = \"select 1\"\n " + tc.queryDatabase + "\n capture \"insert\" {\n  pipeline = pipeline.q\n }\n}\n"
			require.NoError(t, os.WriteFile(filepath.Join(dir, "mod.fp"), []byte(modFile), 0600))

			w, errorAndWarning := workspace.Load(context.Background(), dir,
				workspace.WithPipelingConnections(map[string]connection.PipelingConnection{"postgres.other": postgres}))
			require.NoError(t, errorAndWarning.Error)

			connectionValue, err := postgres.CtyValue()
			require.NoError(t, err)
			evalContext := &hcl.EvalContext{Variables: map[string]cty.Value{
				schema.BlockTypeConnection: cty.ObjectVal(map[string]cty.Value{
					"postgres": cty.ObjectVal(map[string]cty.Value{"other": connectionValue}),
				}),
			}}

			dependsOn, err := resources.ModConnectionDependsOn(w.Mod)
			require.NoError(t, err)
			assert.Equal(t, tc.wantModDependOn, dependsOn)

			flowpipeResources := w.Mod.GetModResources().(*resources.FlowpipeModResources)

			inputs, err := flowpipeResources.Pipelines["db.pipeline.q"].Steps[0].GetInputs(evalContext)
			require.NoError(t, err)
			// a step holds its own database as a pointer
			database := inputs[schema.AttributeTypeDatabase]
			if pointer, ok := database.(*string); ok {
				database = *pointer
			}
			assert.Equal(t, tc.wantDatabase, database, "query step")

			trigger := flowpipeResources.Triggers["db.trigger.query.q"]
			require.NotNil(t, trigger)
			config, err := trigger.Config.(*resources.TriggerQuery).GetConfig(evalContext, w.Mod)
			require.NoError(t, err)
			assert.Equal(t, tc.wantDatabase, config.(*resources.TriggerQuery).Database, "query trigger")
		})
	}
}

// A connection that has no connection string is refused, and the warning names it without its credentials.
func TestConnectionWithoutConnectionStringKeepsItsCredentialsOutOfTheLog(t *testing.T) {
	test_init.SetAppSpecificConstants()

	secret := "s3cret-key"
	aws := &connection.AwsConnection{
		ConnectionImpl: connection.NewConnectionImpl("aws", "a", hcl.Range{}),
		SecretKey:      &secret,
	}

	dir := t.TempDir()
	modFile := "mod \"db\" {}\n" +
		"pipeline \"q\" {\n step \"query\" \"q\" {\n  sql = \"select 1\"\n  database = connection.aws.a\n }\n}\n" +
		"trigger \"query\" \"q\" {\n sql = \"select 1\"\n database = connection.aws.a\n capture \"insert\" {\n  pipeline = pipeline.q\n }\n}\n"
	require.NoError(t, os.WriteFile(filepath.Join(dir, "mod.fp"), []byte(modFile), 0600))

	w, errorAndWarning := workspace.Load(context.Background(), dir,
		workspace.WithPipelingConnections(map[string]connection.PipelingConnection{"aws.a": aws}))
	require.NoError(t, errorAndWarning.Error)

	connectionValue, err := aws.CtyValue()
	require.NoError(t, err)
	evalContext := &hcl.EvalContext{Variables: map[string]cty.Value{
		schema.BlockTypeConnection: cty.ObjectVal(map[string]cty.Value{
			"aws": cty.ObjectVal(map[string]cty.Value{"a": connectionValue}),
		}),
	}}

	var logged bytes.Buffer
	previous := slog.Default()
	t.Cleanup(func() { slog.SetDefault(previous) })
	// JSON, as Flowpipe logs: it writes out every field of a value
	slog.SetDefault(slog.New(slog.NewJSONHandler(&logged, nil)))

	flowpipeResources := w.Mod.GetModResources().(*resources.FlowpipeModResources)

	_, err = flowpipeResources.Pipelines["db.pipeline.q"].Steps[0].GetInputs(evalContext)
	require.ErrorContains(t, err, "only connections which implement GetConnectionString() are supported")
	_, err = flowpipeResources.Triggers["db.trigger.query.q"].Config.(*resources.TriggerQuery).GetConfig(evalContext, w.Mod)
	require.ErrorContains(t, err, "only connections which implement GetConnectionString() are supported")

	assert.Equal(t, 2, bytes.Count(logged.Bytes(), []byte(`"connection":"aws.a","type":"aws"`)), logged.String())
	assert.NotContains(t, logged.String(), secret)
}
