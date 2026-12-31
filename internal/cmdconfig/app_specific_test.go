package cmdconfig

import (
	"testing"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/turbot/pipe-fittings/v2/permitted_paths"
)

// The library's path limit does not cover what steps read, so Flowpipe leaves it off.
func TestPermittedRootPathsIsNotOffered(t *testing.T) {
	t.Setenv("FLOWPIPE_PERMITTED_ROOT_PATHS", t.TempDir())
	viper.Set("main.version", "0.0.0-test.0")
	t.Cleanup(permitted_paths.Reset)

	SetAppSpecificConstants()
	permitted_paths.Reset()

	assert.False(t, permitted_paths.Enabled())
}
