package manager

import (
	"context"
	"io"
	"os"
	"reflect"
	"strings"
	"testing"

	"github.com/Masterminds/semver/v3"
	"github.com/turbot/flowpipe/internal/output"
	"github.com/turbot/pipe-fittings/v2/app_specific"
)

func TestWithServerConfig(t *testing.T) {
	tests := map[string]string{
		"local":     "localhost",
		"localhost": "localhost",
		"":          "localhost",
		"network":   "",
		"127.0.0.1": "127.0.0.1",
		"10.0.0.5":  "10.0.0.5",
	}
	hosts := []string{"example.com", ".proxy.example"}
	for listen, want := range tests {
		m := &Manager{HTTPAddress: "preset"}
		WithServerConfig(listen, 7777, hosts)(m)
		if m.HTTPAddress != want {
			t.Errorf("listen %q: HTTPAddress = %q, want %q", listen, m.HTTPAddress, want)
		}
		if m.HTTPPort != 7777 {
			t.Errorf("listen %q: HTTPPort = %d, want 7777", listen, m.HTTPPort)
		}
		if !reflect.DeepEqual(m.allowedHosts, hosts) {
			t.Errorf("listen %q: allowedHosts = %v, want %v", listen, m.allowedHosts, hosts)
		}
	}
}

func TestNetworkListenWarning(t *testing.T) {
	want := "Warning: the API has no authentication and is reachable from the network. Anyone who can reach port 7103 can run your pipelines and read your variables. Restrict access with a firewall or a proxy."
	if got := networkListenWarning(7103); got != want {
		t.Errorf("got %q, want %q", got, want)
	}
}

func TestRenderServerStartOutput_NetworkWarning(t *testing.T) {
	serverMode, version := output.IsServerMode, app_specific.AppVersion
	t.Cleanup(func() { output.IsServerMode, app_specific.AppVersion = serverMode, version })
	output.IsServerMode = true
	app_specific.AppVersion = semver.MustParse("0.0.0-test.0")

	// no server is started here: a test must not open the API, which has no authentication, to the network
	tests := map[string]bool{
		"local":     false,
		"127.0.0.1": false,
		"network":   true,
		"10.0.0.5":  true,
	}
	for listen, wantWarning := range tests {
		m := NewManager(context.Background(), WithServerConfig(listen, 7103, nil))
		printed := captureStdout(t, m.renderServerStartOutput)
		if !strings.Contains(printed, "Listening") {
			t.Fatalf("listen %q: the start output was not printed: %q", listen, printed)
		}
		if got := strings.Contains(printed, networkListenWarning(7103)); got != wantWarning {
			t.Errorf("listen %q: warning printed = %v, want %v: %q", listen, got, wantWarning, printed)
		}
	}
}

// captureStdout returns what f writes to stdout
func captureStdout(t *testing.T, f func()) string {
	t.Helper()
	file, err := os.CreateTemp(t.TempDir(), "stdout")
	if err != nil {
		t.Fatal(err)
	}
	defer file.Close()

	stdout := os.Stdout
	os.Stdout = file
	defer func() { os.Stdout = stdout }()
	f()

	if _, err := file.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	printed, err := io.ReadAll(file)
	if err != nil {
		t.Fatal(err)
	}
	return string(printed)
}
