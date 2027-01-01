package flowpipeconfig

import (
	"context"
	"os"
	"path/filepath"
	"testing"

	"github.com/fsnotify/fsnotify"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/tests/test_init"
)

// Each mistake is reported with its file and line, and never with a value from the file.
func TestMistakesErrorNamesThePlaceAndNoValue(t *testing.T) {
	test_init.SetAppSpecificConstants()

	tests := map[string]struct {
		config string
		want   string // what the mistake is
		line   string
	}{
		"missing value":             {"connection \"slack\" \"x\" {\n  token =\n}\n", "Invalid expression", "2"},
		"unclosed string":           {"connection \"slack\" \"x\" {\n  token = \"hunter2\n}\n", "Invalid multi-line string", "2"},
		"single quotes":             {"connection \"slack\" \"x\" {\n  token = 'hunter2'\n}\n", "Invalid character", "2"},
		"unquoted value":            {"connection \"slack\" \"x\" {\n  token = hunter2\n}\n", "Unknown variable", "2"},
		"value read as function":    {"connection \"slack\" \"x\" {\n  token = hunter2(1)\n}\n", "Call to unknown function", "2"},
		"function quotes a value":   {"connection \"slack\" \"x\" {\n  token = parseint(\"hunter2\", 10)\n}\n", "Invalid function argument", "2"},
		"unknown setting":           {"connection \"slack\" \"x\" {\n  token = \"hunter2\"\n  tokn = \"hunter2\"\n}\n", "An argument named \"tokn\" is not expected here", "3"},
		"missing setting":           {"notifier \"x\" {\n  title = \"hunter2\"\n  notify {\n  }\n}\n", "Missing required attribute: integration", "3"},
		"unknown block":             {"\nconection \"slack\" \"x\" {\n  token = \"hunter2\"\n}\n", "Blocks of type \"conection\" are not expected here", "2"},
		"unknown connection type":   {"\nconnection \"slak\" \"x\" {\n  token = \"hunter2\"\n}\n", "slak", "2"},
		"wrong type of value":       {"connection \"slack\" \"x\" {\n  token = [\"hunter2\"]\n}\n", "Unsuitable value type", "2"},
		"value not accepted":        {"\nintegration \"email\" \"x\" {\n  from = \"a\"\n  smtp_host = \"b\"\n  smtp_tls = \"hunter2\"\n}\n", "Attribute smtp_tls must be one of auto, off, required: email.x", "2"},
		"settings that clash":       {"\nintegration \"slack\" \"x\" {\n  token = \"hunter2\"\n  webhook_url = \"hunter2\"\n}\n", "mutually exclusive: slack.x", "2"},
		"credential":                {"credential \"slack\" \"x\" {\n  token = hunter2\n}\n", "", "2"},
		"credential setting":        {"credential \"aws\" \"x\" {\n  secret_key = \"hunter2\"\n}\n", "", "1"},
		"notifier without notify":   {"\n\nnotifier \"x\" {\n  title = \"hunter2\"\n}\n", "must have at least one notify block", "3"},
		"value a decoder panics on": {"\nintegration \"slack\" \"x\" {\n  token = \"hunter2\"\n  title = null\n}\n", "unexpected value in block", "2"},
		"unknown integration":       {"notifier \"x\" {\n  notify {\n    integration = integration.slack.hunter2\n  }\n}\n", "Unsupported attribute", "3"},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "conn.fpc")
			require.NoError(t, os.WriteFile(file, []byte(test.config), 0600))

			_, errorAndWarnings, mistakes := loadFlowpipeConfig([]string{filepath.Dir(file)})
			require.Error(t, errorAndWarnings.Error)

			got := mistakesError(mistakes).Error()
			assert.Contains(t, got, test.want)
			assert.Contains(t, got, file+":"+test.line+",")
			assert.NotContains(t, got, "hunter2")
		})
	}
}

// An import is reported at the import block, as the files it reads are not the ones being edited.
func TestMistakesErrorPointsAtTheImportThatFailed(t *testing.T) {
	test_init.SetAppSpecificConstants()

	source := filepath.Join(t.TempDir(), "source.spc")
	require.NoError(t, os.WriteFile(source, []byte("connection \"slack\" {\n  plugin = \"slack\"\n  token = \"hunter2\n}\n"), 0600))

	for _, blockType := range []string{"credential_import", "connection_import"} {
		t.Run(blockType, func(t *testing.T) {
			file := filepath.Join(t.TempDir(), "conn.fpc")
			require.NoError(t, os.WriteFile(file, []byte("\n"+blockType+" \"x\" {\n  source = \""+source+"\"\n}\n"), 0600))

			_, errorAndWarnings, mistakes := loadFlowpipeConfig([]string{filepath.Dir(file)})
			require.Error(t, errorAndWarnings.Error)

			got := mistakesError(mistakes).Error()
			assert.Contains(t, got, "failed to import")
			assert.Contains(t, got, file+":2,")
			assert.NotContains(t, got, "hunter2")
		})
	}
}

func TestReloadErrorIsRepeatedOnlyForASave(t *testing.T) {
	test_init.SetAppSpecificConstants()

	file := filepath.Join(t.TempDir(), "conn.fpc")
	write := func(content string) { require.NoError(t, os.WriteFile(file, []byte(content), 0600)) }

	var reported []string
	config := NewFlowpipeConfig([]string{filepath.Dir(file)})
	config.OnFileWatcherError = func(_ context.Context, err error) { reported = append(reported, err.Error()) }
	reload := func(op fsnotify.Op) {
		config.handleFileWatcherEvent(context.Background(), []fsnotify.Event{{Name: file, Op: op}})
	}

	write("connection \"slack\" \"x\" {\n  token =\n}\n")
	reload(fsnotify.Write)
	reload(fsnotify.Chmod)
	reload(fsnotify.Create)
	assert.Len(t, reported, 1, "events that are not a save do not repeat the error")
	reload(fsnotify.Remove)
	assert.Len(t, reported, 2, "a save with the mistake still in the file reports it again")

	write("connection \"slack\" \"x\" {\n  token = \"a\"\n}\n")
	reload(fsnotify.Write)
	assert.Len(t, reported, 2)
	assert.Contains(t, config.PipelingConnections, "slack.x")

	// the permissions alone can break the file, and mend it
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	require.NoError(t, os.Chmod(file, 0000))
	reload(fsnotify.Chmod)
	require.Len(t, reported, 3)
	assert.Contains(t, reported[2], file)
	assert.Contains(t, config.PipelingConnections, "slack.x", "the previous config stays in use")
}
