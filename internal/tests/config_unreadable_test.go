package pipeline

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/require"
	"github.com/turbot/flowpipe/internal/flowpipeconfig"
	"github.com/turbot/flowpipe/internal/tests/test_init"
)

// A config file that cannot be read fails the load, rather than leaving its connections out.
func TestUnreadableConfigFileFailsTheLoad(t *testing.T) {
	if os.Geteuid() == 0 {
		t.Skip("root can read any file")
	}
	test_init.SetAppSpecificConstants()

	dir := t.TempDir()
	require.NoError(t, os.WriteFile(filepath.Join(dir, "conn.fpc"), []byte("connection \"sqlite\" \"a\" {\n file_name = \"a.db\"\n}\n"), 0000))

	_, errorAndWarning := flowpipeconfig.LoadFlowpipeConfig([]string{dir})

	require.ErrorContains(t, errorAndWarning.Error, "conn.fpc")
}
