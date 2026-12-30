package manager

import (
	"reflect"
	"testing"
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
