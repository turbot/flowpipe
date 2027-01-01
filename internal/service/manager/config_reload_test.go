package manager

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/es/db"
	"github.com/turbot/flowpipe/internal/output"
	"github.com/turbot/flowpipe/internal/service/api"
	"github.com/turbot/flowpipe/internal/tests/test_init"
	"github.com/turbot/pipe-fittings/v2/cache"
	"github.com/turbot/pipe-fittings/v2/connection"
	"github.com/turbot/pipe-fittings/v2/constants"
)

const reloadTestMod = `mod "reload_test" {
}

pipeline "p" {
  step "query" "q" {
    database = connection.postgres.x
    sql      = "select 1"
  }
}
`

func postgresConfig(name string, password string) string {
	return "connection \"postgres\" \"" + name + "\" {\n  password = " + password + "\n}\n"
}

// The files are watched as they are by a running server, and what it prints is read back.
func TestEditedConfigMistakesReachTheServerOutput(t *testing.T) {
	cache.ResetAllCache()
	cache.GetCache().SetWithTTL("salt", "test-salt", time.Hour)
	test_init.SetAppSpecificConstants()

	dir := t.TempDir()
	modFile, configFile := filepath.Join(dir, "mod.fp"), filepath.Join(dir, "conn.fpc")
	save := func(path string, content string) { require.NoError(t, os.WriteFile(path, []byte(content), 0600)) }
	save(modFile, reloadTestMod)
	save(configFile, postgresConfig("x", `"first"`))

	for key, value := range map[string]any{constants.ArgModLocation: dir, constants.ArgConfigPath: dir, constants.ArgWatch: true} {
		previous := viper.Get(key)
		t.Cleanup(func() { viper.Set(key, previous) })
		viper.Set(key, value)
	}

	serverLog, err := os.Create(filepath.Join(t.TempDir(), "server.log"))
	require.NoError(t, err)
	stdout, serverMode := os.Stdout, output.IsServerMode
	os.Stdout, output.IsServerMode = serverLog, true
	t.Cleanup(func() {
		os.Stdout, output.IsServerMode = stdout, serverMode
		serverLog.Close()
	})

	m := NewManager(context.Background())
	m.startup = startAPI // what sets up the watchers; the API itself is not started
	m.apiService = &api.APIService{}
	require.NoError(t, m.initializeResources())

	// the config file watcher can't be stopped, so cut it off before the files go
	watched, err := db.GetFlowpipeConfig()
	require.NoError(t, err)
	t.Cleanup(func() {
		watched.OnFileWatcherEvent, watched.OnFileWatcherError = nil, nil
		m.workspace.Close()
	})

	read := 0
	// printed waits for the server to print text, and returns everything printed since the last call
	printed := func(text string) string {
		var since string
		require.Eventually(t, func() bool {
			all, err := os.ReadFile(serverLog.Name())
			since = string(all[read:])
			return err == nil && strings.Contains(since, text)
		}, 15*time.Second, 20*time.Millisecond, "the server did not print %q", text)
		read += len(since)
		return since
	}
	password := func() string {
		config, err := db.GetFlowpipeConfig()
		require.NoError(t, err)
		x, ok := config.PipelingConnections["postgres.x"].(*connection.PostgresConnection)
		if !ok || x.Password == nil {
			return ""
		}
		return *x.Password
	}

	// a mistake in the mod is reported as before
	save(modFile, strings.Replace(reloadTestMod, `"select 1"`, "", 1))
	assert.Contains(t, printed(modFile+":7,"), "Failed watching workspace for mod mod.reload_test")
	save(modFile, reloadTestMod)
	printed("Reloaded")

	mistakes := map[string]struct {
		config string
		at     string
	}{
		"syntax":          {postgresConfig("x", `"hunter2`), configFile + ":2,"},
		"unquoted value":  {postgresConfig("x", `hunter2`), configFile + ":2,"},
		"unknown setting": {postgresConfig("x", "\"hunter2\"\n  pasword = \"hunter2\""), configFile + ":3,"},
	}
	for name, mistake := range mistakes {
		save(configFile, mistake.config)
		got := printed(mistake.at)
		assert.Contains(t, got, "Failed reloading config, still using the previous one", name)
		assert.NotContains(t, got, "hunter2", name)
		assert.Equal(t, "first", password(), name)
	}

	if os.Geteuid() != 0 { // root can read any file
		require.NoError(t, os.Chmod(configFile, 0000))
		printed("failed to read config file " + configFile)
		assert.Equal(t, "first", password())
		require.NoError(t, os.Chmod(configFile, 0600))
	}

	// a config the mod can't use is reported too
	save(configFile, postgresConfig("y", `"hunter2"`))
	got := printed(modFile)
	assert.Contains(t, got, "Failed loading the mod with the edited config")
	assert.NotContains(t, got, "hunter2")

	// once fixed, the new config is used
	save(configFile, postgresConfig("x", `"second"`))
	require.Eventually(t, func() bool { return password() == "second" }, 15*time.Second, 20*time.Millisecond)
}
