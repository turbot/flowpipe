package cmd

import "testing"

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
