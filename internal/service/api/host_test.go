package api

import (
	"net/http"
	"net/http/httptest"
	"slices"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestParseAllowedHosts(t *testing.T) {
	tests := map[string]struct {
		value   string
		want    []string
		wantErr bool
	}{
		"empty":                  {value: ""},
		"only commas and spaces": {value: " , ,, "},
		"list":                   {value: "proxy.example.com,flowpipe.internal", want: []string{"proxy.example.com", "flowpipe.internal"}},
		"spaces":                 {value: "  proxy.example.com ,  flowpipe.internal  ", want: []string{"proxy.example.com", "flowpipe.internal"}},
		"upper case":             {value: "Proxy.EXAMPLE.com", want: []string{"proxy.example.com"}},
		"trailing dot":           {value: "proxy.example.com.", want: []string{"proxy.example.com"}},
		"domain and subdomains":  {value: ".example.com", want: []string{".example.com"}},
		"single label":           {value: "my-proxy", want: []string{"my-proxy"}},
		"URL":                    {value: "http://x", wantErr: true},
		"space in a name":        {value: "a b", wantErr: true},
		"port":                   {value: "x:80", wantErr: true},
		"wildcard":               {value: "*.example.com", wantErr: true},
		"empty label":            {value: "example..com", wantErr: true},
		"one bad name in a list": {value: "example.com,example.com/path", wantErr: true},
	}
	for name, test := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := ParseAllowedHosts(test.value)
			if test.wantErr {
				if err == nil || !strings.Contains(err.Error(), "--allowed-hosts") {
					t.Fatalf("expected an error that names --allowed-hosts, got %v", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if !slices.Equal(got, test.want) {
				t.Fatalf("got %q, want %q", got, test.want)
			}
		})
	}
}

func TestIsAllowedHost(t *testing.T) {
	allowed := []string{".example.com", "proxy.internal"}
	tests := map[string]bool{
		"example.com":              true,
		"flowpipe.example.com":     true,
		"a.b.example.com":          true,
		"proxy.internal":           true,
		"evilexample.com":          false,
		"example.com.evil.example": false,
		"a.proxy.internal":         false,
		"internal":                 false,
		"example.co":               false,
		"flowpipe.example.com2":    false,
	}
	for host, want := range tests {
		if got := isAllowedHost(host, allowed); got != want {
			t.Errorf("isAllowedHost(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestIsLoopbackAddress(t *testing.T) {
	tests := map[string]bool{
		"localhost":         true,
		"127.0.0.1":         true,
		"127.4.5.6":         true,
		"::1":               true,
		"":                  false,
		"0.0.0.0":           false,
		"::":                false,
		"10.0.0.5":          false,
		"localhost.example": false,
		"foo.localhost":     false,
		"evil.example":      false,
	}
	for host, want := range tests {
		if got := IsLoopbackAddress(host); got != want {
			t.Errorf("IsLoopbackAddress(%q) = %v, want %v", host, got, want)
		}
	}
}

func TestListensOnLoopbackOnly(t *testing.T) {
	tests := map[string]bool{
		"localhost": true,
		"127.0.0.1": true,
		"::1":       true,
		"":          false,
		"0.0.0.0":   false,
		"10.0.0.5":  false,
	}
	for address, want := range tests {
		api := &APIService{HTTPAddress: address}
		if got := api.listensOnLoopbackOnly(); got != want {
			t.Errorf("listensOnLoopbackOnly() with HTTPAddress %q = %v, want %v", address, got, want)
		}
	}
}

func TestHostname(t *testing.T) {
	tests := map[string]string{
		"localhost:7103":   "localhost",
		"[::1]:7103":       "::1",
		"127.0.0.1:7103":   "127.0.0.1",
		"EXAMPLE.com.":     "example.com",
		"Example.COM:7103": "example.com",
		"":                 "",
	}
	for hostPort, want := range tests {
		if got := hostname(hostPort); got != want {
			t.Errorf("hostname(%q) = %q, want %q", hostPort, got, want)
		}
	}
}

func TestAllowedHostMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(allowedHostMiddleware([]string{".example.com", "proxy.internal"}))
	router.GET("/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	tests := []struct {
		name string
		host string
		want int
	}{
		{"localhost", "localhost:7103", http.StatusOK},
		{"loopback IP", "127.0.0.1:7103", http.StatusOK},
		{"other loopback IP", "127.4.5.6:7103", http.StatusOK},
		{"IPv6 loopback", "[::1]:7103", http.StatusOK},
		{"no host", "", http.StatusOK},
		{"allowed host", "proxy.internal", http.StatusOK},
		{"allowed host with a port", "proxy.internal:443", http.StatusOK},
		{"allowed domain", "example.com", http.StatusOK},
		{"subdomain of an allowed domain", "flowpipe.example.com", http.StatusOK},
		{"forged host", "evil.example:7103", http.StatusForbidden},
		{"subdomain of an allowed host", "a.proxy.internal", http.StatusForbidden},
		{"all addresses", "0.0.0.0:7103", http.StatusForbidden},
		{"LAN IP", "192.168.1.10:7103", http.StatusForbidden},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(http.MethodGet, "/x", nil)
			r.Host = test.host
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != test.want {
				t.Fatalf("got status %d and body %q, want status %d", w.Code, w.Body.String(), test.want)
			}
			if test.want == http.StatusForbidden && !strings.Contains(w.Body.String(), "--allowed-hosts") {
				t.Fatalf("expected a body that names --allowed-hosts, got %q", w.Body.String())
			}
		})
	}
}
