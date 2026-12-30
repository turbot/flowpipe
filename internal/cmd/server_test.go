package cmd

import (
	"context"
	"os"
	"strings"
	"testing"

	"github.com/spf13/cobra"
	"github.com/spf13/viper"
	localcmdconfig "github.com/turbot/flowpipe/internal/cmdconfig"
)

func TestServerCmdFlagDefaults(t *testing.T) {
	cmd := serverCmd()
	tests := map[string]string{
		"listen":        "local",
		"allowed-hosts": "",
	}
	for name, want := range tests {
		flag := cmd.Flags().Lookup(name)
		if flag == nil {
			t.Fatalf("flag %q is not defined", name)
		}
		if flag.DefValue != want {
			t.Errorf("flag %q default = %q, want %q", name, flag.DefValue, want)
		}
	}
}

// TestServerCmdEnvironment runs `flowpipe server`, up to the start of the server, and checks which environment variables
// change its settings
func TestServerCmdEnvironment(t *testing.T) {
	type settings struct {
		listen, output string
		port           int
	}
	tests := map[string]struct {
		env  map[string]string
		want settings
	}{
		"no variables":         {nil, settings{"local", "pretty", 7103}},
		"no prefix is ignored": {map[string]string{"LISTEN": "network", "PORT": "8111", "OUTPUT": "plain"}, settings{"local", "pretty", 7103}},
		"FLOWPIPE_ is used":    {map[string]string{"FLOWPIPE_LISTEN": "network", "FLOWPIPE_PORT": "8112"}, settings{"network", "pretty", 8112}},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			viper.Reset()
			t.Cleanup(viper.Reset)
			// remove the FLOWPIPE_ variables of the machine that runs the test; Setenv puts them back at the end
			for _, entry := range os.Environ() {
				if key, _, _ := strings.Cut(entry, "="); strings.HasPrefix(key, "FLOWPIPE_") {
					t.Setenv(key, "")
					os.Unsetenv(key)
				}
			}
			t.Setenv("FLOWPIPE_INSTALL_DIR", t.TempDir())
			t.Setenv("FLOWPIPE_UPDATE_CHECK", "false")
			for key, value := range test.env {
				t.Setenv(key, value)
			}
			viper.SetDefault("main.version", "0.0.0-test.0")
			localcmdconfig.SetAppSpecificConstants()

			root := rootCommand()
			server, _, err := root.Find([]string{"server"})
			if err != nil {
				t.Fatal(err)
			}
			var got settings
			server.Run = func(*cobra.Command, []string) {
				got = settings{viper.GetString("listen"), viper.GetString("output"), viper.GetInt("port")}
			}
			root.SetArgs([]string{"server"})
			if err := root.ExecuteContext(context.Background()); err != nil {
				t.Fatal(err)
			}
			if got != test.want {
				t.Errorf("settings = %+v, want %+v", got, test.want)
			}
		})
	}
}
