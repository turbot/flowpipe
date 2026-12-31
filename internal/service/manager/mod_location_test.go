package manager

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/spf13/viper"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	fpconstants "github.com/turbot/flowpipe/internal/constants"
	"github.com/turbot/flowpipe/internal/flowpipeconfig"
	"github.com/turbot/flowpipe/internal/tests/test_init"
	"github.com/turbot/pipe-fittings/v2/cache"
	"github.com/turbot/pipe-fittings/v2/constants"
)

// Relative database files, file() and the data folder are resolved against the mod location held in viper,
// which loading a mod leaves as the absolute folder of the mod file.
func TestLoadModSetsAbsoluteModLocation(t *testing.T) {
	test_init.SetAppSpecificConstants()

	dir := t.TempDir()
	require.NoError(t, os.Mkdir(filepath.Join(dir, "m"), 0700))
	require.NoError(t, os.WriteFile(filepath.Join(dir, "m", "mod.fp"), []byte("mod \"m\" {}\n"), 0600))
	t.Chdir(dir)

	cache.GetCache().SetWithTTL(fpconstants.FlowpipeConfigCacheKey, &flowpipeconfig.FlowpipeConfig{}, time.Hour)

	previous := viper.GetString(constants.ArgModLocation)
	t.Cleanup(func() { viper.Set(constants.ArgModLocation, previous) })
	viper.Set(constants.ArgModLocation, "m")

	require.NoError(t, NewManager(context.Background()).loadMod())

	// the temp folder may be reached through a symlink, so compare with the working directory's own spelling
	want, err := filepath.Abs("m")
	require.NoError(t, err)
	assert.Equal(t, want, viper.GetString(constants.ArgModLocation))
}
