package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/spf13/viper"
	"github.com/turbot/flowpipe/internal/resources"
	"github.com/turbot/flowpipe/internal/service/config"
	"github.com/turbot/flowpipe/internal/service/es"
	"github.com/turbot/flowpipe/internal/util"
	"github.com/turbot/pipe-fittings/v2/cache"
	"github.com/turbot/pipe-fittings/v2/modconfig"
)

const (
	hostGuardMessage   = "is not allowed: with --listen local the control API accepts only localhost"
	originGuardMessage = "cross-origin request rejected"
	forgedHost         = "evil.example:7103"
	localHost          = "localhost:7103"
)

// publicRoutes are the routes that anyone who can reach the server can call. The webhook, form, Slack and Teams
// routes check the hash in their URL. Every other route is a control route, which has a guard.
var publicRoutes = map[string]bool{
	"GET /api/:api_version/service":                        true,
	"GET /api/:api_version/hook/:hook/:hash":               true,
	"POST /api/:api_version/hook/:hook/:hash":              true,
	"GET /api/:api_version/form/:id/:hash":                 true,
	"POST /api/:api_version/form/:id/:hash/submit":         true,
	"POST /api/:api_version/integration/slack/:id/:hash":   true,
	"POST /api/:api_version/integration/msteams/:id/:hash": true,
}

// a request from the CLI (--host), flowpipe-sdk-go, curl or a server: no Origin and no Sec-Fetch-Site
var cliHeaders = http.Header{"Content-Type": {"application/json"}}

// a simple POST from a page on another site, which a browser sends with no preflight
var crossSiteHeaders = http.Header{
	"Origin":         {"https://evil.example"},
	"Sec-Fetch-Site": {"cross-site"},
	"Content-Type":   {"text/plain"},
}

// newTestRouter returns the router of a server, as `flowpipe server` creates it, for an HTTPAddress such as
// "localhost" (--listen local) or "" (--listen network)
func newTestRouter(t *testing.T, address string, allowedHosts ...string) *gin.Engine {
	t.Helper()
	gin.SetMode(gin.TestMode)
	// the production defaults, so that the size limit and the rate limit do not stop the test requests
	for _, key := range []string{"web.rate.fill", "web.rate.burst", "web.request.size_limit"} {
		if !viper.IsSet(key) {
			setViper(t, key, config.ConfigDefaults[key])
		}
	}
	// the form, Slack and Teams routes read the global salt: put one in the cache, so that they do not create the
	// salt file
	cache.GetCache().SetWithTTL("salt", "router-test-salt", time.Hour)
	api := &APIService{
		ctx: context.Background(),
		// the webhook route reads the name of the root mod
		EsService:    &es.ESService{RootMod: &modconfig.Mod{}},
		HTTPAddress:  address,
		allowedHosts: allowedHosts,
	}
	return api.newRouter()
}

// send sends a request with no body. The handlers of the POST routes reject it before they do any work.
func send(router http.Handler, method, path, host string, header http.Header) *httptest.ResponseRecorder {
	r := httptest.NewRequest(method, path, nil)
	r.Host = host
	for name, values := range header {
		r.Header[name] = values
	}
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	return w
}

func rejectedByGuard(w *httptest.ResponseRecorder) bool {
	body := w.Body.String()
	return strings.Contains(body, hostGuardMessage) || strings.Contains(body, originGuardMessage)
}

func requireHostRejected(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), hostGuardMessage) {
		t.Fatalf("expected the host guard to reject the request with status 403, got status %d and body %q", w.Code, w.Body.String())
	}
}

func requireOriginRejected(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), originGuardMessage) {
		t.Fatalf("expected the cross-origin guard to reject the request with status 403, got status %d and body %q", w.Code, w.Body.String())
	}
}

func requireSecurityHeaders(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	for name, want := range map[string]string{"X-Content-Type-Options": "nosniff", "X-Frame-Options": "SAMEORIGIN"} {
		if got := w.Header().Get(name); got != want {
			t.Errorf("status %d: %s = %q, want %q", w.Code, name, got, want)
		}
	}
}

func requireNotRejectedByGuard(t *testing.T, w *httptest.ResponseRecorder) {
	t.Helper()
	if rejectedByGuard(w) {
		t.Fatalf("expected no guard to reject the request, got status %d and body %q", w.Code, w.Body.String())
	}
}

// concretePath returns a request path for a route pattern, such as /api/latest/pipeline/x/command for
// /api/:api_version/pipeline/:pipeline_name/command
func concretePath(pattern string) string {
	segments := strings.Split(pattern, "/")
	for i, segment := range segments {
		switch {
		case segment == ":api_version":
			segments[i] = "latest"
		case strings.HasPrefix(segment, ":"), strings.HasPrefix(segment, "*"):
			segments[i] = "x"
		}
	}
	return strings.Join(segments, "/")
}

func isSafeMethod(method string) bool {
	return method == http.MethodGet || method == http.MethodHead || method == http.MethodOptions
}

func TestRouter_ControlRoutes(t *testing.T) {
	local := newTestRouter(t, "localhost")
	network := newTestRouter(t, "")

	routes := []struct{ method, path string }{
		{http.MethodPost, "/api/latest/pipeline/poc.pipeline.hello/command"},
		{http.MethodGet, "/api/latest/pipeline"},
		{http.MethodGet, "/api/latest/variable"},
		{http.MethodGet, "/api/latest/variable/x"},
		{http.MethodPost, "/api/latest/process/x/command"},
		{http.MethodGet, "/api/latest/process"},
		{http.MethodPost, "/api/latest/trigger/x/command"},
		{http.MethodGet, "/api/latest/integration"},
		{http.MethodGet, "/api/latest/integration/x"},
		{http.MethodGet, "/api/latest/notifier"},
		{http.MethodGet, "/api/latest/mod/x"},
		{http.MethodGet, "/api/v0/variable"},
	}
	for _, route := range routes {
		t.Run(route.method+" "+route.path, func(t *testing.T) {
			// DNS rebinding: a page on evil.example, which resolves to 127.0.0.1, is on the same origin as the server
			requireHostRejected(t, send(local, route.method, route.path, forgedHost, nil))
			// with --listen network the operator's proxy or firewall owns the Host check
			requireNotRejectedByGuard(t, send(network, route.method, route.path, forgedHost, cliHeaders))

			for name, router := range map[string]*gin.Engine{"local": local, "network": network} {
				t.Run(name, func(t *testing.T) {
					if route.method == http.MethodPost {
						// CSRF: a page on another site sends a simple POST, with no preflight
						requireOriginRejected(t, send(router, route.method, route.path, localHost, crossSiteHeaders))
					}
					requireNotRejectedByGuard(t, send(router, route.method, route.path, localHost, cliHeaders))
				})
			}
		})
	}
}

func TestRouter_HostGuardByListenAddress(t *testing.T) {
	tests := []struct {
		name         string
		address      string
		allowedHosts []string
		host         string
		wantRejected bool
	}{
		{"localhost, forged host", "localhost", nil, forgedHost, true},
		{"localhost, localhost", "localhost", nil, localHost, false},
		{"localhost, loopback IP", "localhost", nil, "127.0.0.1:7103", false},
		{"localhost, IPv6 loopback", "localhost", nil, "[::1]:7103", false},
		{"localhost, no host", "localhost", nil, "", false},
		{"localhost, LAN IP", "localhost", nil, "192.168.1.10:7103", true},
		{"localhost, allowed host", "localhost", []string{"proxy.internal"}, "proxy.internal", false},
		{"localhost, subdomain of an allowed domain", "localhost", []string{".example.com"}, "flowpipe.example.com", false},
		{"localhost, host that is not allowed", "localhost", []string{".example.com"}, forgedHost, true},
		{"loopback IP, forged host", "127.0.0.1", nil, forgedHost, true},
		{"IPv6 loopback, forged host", "[::1]", nil, forgedHost, true},
		{"all addresses, forged host", "", nil, forgedHost, false},
		{"LAN IP, forged host", "10.0.0.5", nil, forgedHost, false},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			router := newTestRouter(t, test.address, test.allowedHosts...)
			w := send(router, http.MethodGet, "/api/latest/variable", test.host, nil)
			if test.wantRejected {
				requireHostRejected(t, w)
			} else {
				requireNotRejectedByGuard(t, w)
			}
		})
	}
}

func TestRouter_PublicRoutes(t *testing.T) {
	routes := []struct{ method, path string }{
		{http.MethodGet, "/api/latest/service"},
		{http.MethodGet, "/api/latest/hook/x/y"},
		{http.MethodPost, "/api/latest/hook/x/y"},
		{http.MethodGet, "/api/latest/form/x/y"},
		{http.MethodPost, "/api/latest/form/x/y/submit"},
		{http.MethodPost, "/api/latest/integration/slack/x/y"},
		{http.MethodPost, "/api/latest/integration/msteams/x/y"},
		{http.MethodGet, "/form/"},
	}
	for name, router := range map[string]*gin.Engine{"local": newTestRouter(t, "localhost"), "network": newTestRouter(t, "")} {
		for _, route := range routes {
			t.Run(name+" "+route.method+" "+route.path, func(t *testing.T) {
				// a page on another site, with a forged Host: the hash in the URL protects these routes
				requireNotRejectedByGuard(t, send(router, route.method, route.path, forgedHost, crossSiteHeaders))
			})
		}
		t.Run(name+" service", func(t *testing.T) {
			w := send(router, http.MethodGet, "/api/latest/service", forgedHost, crossSiteHeaders)
			if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), `"UP"`) {
				t.Fatalf("got status %d and body %q, want status 200 and a body that contains \"UP\"", w.Code, w.Body.String())
			}
		})
	}
}

// TestRouter_EveryControlRouteIsGuarded fails for a new route that no guard protects. Register a control route in
// the control group of newRouter, or list a route in publicRoutes if anyone who can reach the server may call it.
func TestRouter_EveryControlRouteIsGuarded(t *testing.T) {
	local := newTestRouter(t, "localhost")
	network := newTestRouter(t, "")

	registeredPublic := map[string]bool{}
	controlRoutes := 0
	for _, route := range local.Routes() {
		key := route.Method + " " + route.Path
		if publicRoutes[key] {
			registeredPublic[key] = true
			continue
		}
		controlRoutes++
		path := concretePath(route.Path)
		t.Run(key, func(t *testing.T) {
			w := send(local, route.Method, path, forgedHost, nil)
			if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), hostGuardMessage) {
				t.Fatalf("%s is not a public route, but the host guard does not protect it (status %d, body %q). Register it in the control group of newRouter, or list it in publicRoutes.", key, w.Code, w.Body.String())
			}
			if isSafeMethod(route.Method) {
				return
			}
			for name, router := range map[string]*gin.Engine{"local": local, "network": network} {
				w := send(router, route.Method, path, localHost, crossSiteHeaders)
				if w.Code != http.StatusForbidden || !strings.Contains(w.Body.String(), originGuardMessage) {
					t.Fatalf("%s: %s is not a public route, but the cross-origin guard does not protect it (status %d, body %q). Register it in the control group of newRouter, or list it in publicRoutes.", name, key, w.Code, w.Body.String())
				}
			}
		})
	}
	if controlRoutes == 0 {
		t.Fatal("found no control routes")
	}
	for key := range publicRoutes {
		if !registeredPublic[key] {
			t.Errorf("%s is listed in publicRoutes, but the router does not register it", key)
		}
	}
}

func TestConcretePath(t *testing.T) {
	tests := map[string]string{
		"/api/:api_version/service":                              "/api/latest/service",
		"/api/:api_version/pipeline/:pipeline_name/command":      "/api/latest/pipeline/x/command",
		"/api/:api_version/process/:process_id/log/process.json": "/api/latest/process/x/log/process.json",
		"/files/*filepath":                                       "/files/x",
	}
	for pattern, want := range tests {
		if got := concretePath(pattern); got != want {
			t.Errorf("concretePath(%q) = %q, want %q", pattern, got, want)
		}
	}
}

// setViper sets a viper key for the length of a test
func setViper(t *testing.T, key string, value any) {
	t.Helper()
	old := viper.Get(key)
	viper.Set(key, value)
	t.Cleanup(func() { viper.Set(key, old) })
}

func TestRouter_SecurityHeadersOnEveryRoute(t *testing.T) {
	router := newTestRouter(t, "localhost")
	for _, path := range []string{"/api/latest/variable", "/api/latest/service", "/api/latest/hook/x/y"} {
		requireSecurityHeaders(t, send(router, http.MethodGet, path, localHost, nil))
	}
}

func TestRouter_SizeLimitOnControlRoute(t *testing.T) {
	setViper(t, "web.request.size_limit", int64(10))
	router := newTestRouter(t, "localhost")

	r := httptest.NewRequest(http.MethodPost, "/api/latest/pipeline/x/command", strings.NewReader(`{"command":"run","args":{"a":"aaaaaaaaaaaaaaaaaaaa"}}`))
	r.Host = localHost
	r.Header.Set("Content-Type", "application/json")
	w := httptest.NewRecorder()
	router.ServeHTTP(w, r)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("expected status 413, got status %d and body %q", w.Code, w.Body.String())
	}
	requireSecurityHeaders(t, w)
}

func TestRouter_RateLimitOnEveryRoute(t *testing.T) {
	setViper(t, "web.rate.fill", float64(1))
	setViper(t, "web.rate.burst", 3)
	router := newTestRouter(t, "localhost")

	for i := 0; i < 3; i++ {
		if w := send(router, http.MethodGet, "/api/latest/service", localHost, nil); w.Code == http.StatusTooManyRequests {
			t.Fatalf("request %d was limited before the burst of 3 was used", i+1)
		}
	}
	if w := send(router, http.MethodGet, "/api/latest/service", localHost, nil); w.Code != http.StatusTooManyRequests {
		t.Errorf("a public route after the burst: expected status 429, got status %d", w.Code)
	}

	// tollbooth counts each path separately, so a control route has its own burst
	for i := 0; i < 3; i++ {
		send(router, http.MethodGet, "/api/latest/variable", localHost, nil)
	}
	if w := send(router, http.MethodGet, "/api/latest/variable", localHost, nil); w.Code != http.StatusTooManyRequests {
		t.Errorf("a control route after the burst: expected status 429, got status %d", w.Code)
	} else {
		requireSecurityHeaders(t, w)
	}
}

// TestRouter_WebhookWrongHash checks that the webhook route answers 401 for a hash that is not the hash of the trigger
func TestRouter_WebhookWrongHash(t *testing.T) {
	router := newTestRouter(t, "localhost")

	// the trigger of the root mod, whose name is empty in the test router
	trigger := &resources.Trigger{Config: &resources.TriggerHttp{}}
	trigger.GetMetadata().ModFullName = (&modconfig.Mod{}).GetFullName()
	cache.GetCache().SetWithTTL(".trigger.http.x", trigger, time.Hour)
	t.Cleanup(func() { cache.GetCache().Delete(".trigger.http.x") })

	salt, err := util.GetModSaltOrDefault()
	if err != nil {
		t.Fatal(err)
	}
	right, err := util.CalculateHash("x", salt)
	if err != nil {
		t.Fatal(err)
	}

	for _, wrong := range []string{"y", right[:len(right)-1], right + "0", strings.ToUpper(right) + "z"} {
		w := send(router, http.MethodPost, "/api/latest/hook/x/"+wrong, localHost, nil)
		if w.Code != http.StatusUnauthorized {
			t.Errorf("hash %q: got status %d and body %q, want status 401", wrong, w.Code, w.Body.String())
		}
	}
}

func TestDefaultRequestSizeLimit(t *testing.T) {
	if got := config.ConfigDefaults["web.request.size_limit"]; got != 25*1024*1024 {
		t.Fatalf("web.request.size_limit default = %v, want 25 MB", got)
	}
}
