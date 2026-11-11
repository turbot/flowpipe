package api

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/gin-gonic/gin"
)

func TestCrossOriginMiddleware(t *testing.T) {
	gin.SetMode(gin.TestMode)
	router := gin.New()
	router.Use(crossOriginMiddleware())
	router.GET("/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })
	router.POST("/x", func(c *gin.Context) { c.String(http.StatusOK, "ok") })

	tests := []struct {
		name         string
		method       string
		origin       string
		secFetchSite string
		want         int
	}{
		{"CLI, curl or a server", http.MethodPost, "", "", http.StatusOK},
		{"same origin", http.MethodPost, "http://localhost:7103", "same-origin", http.StatusOK},
		{"typed in the address bar or a bookmark", http.MethodPost, "", "none", http.StatusOK},
		{"cross site", http.MethodPost, "https://evil.example", "cross-site", http.StatusForbidden},
		{"same site, other origin", http.MethodPost, "http://localhost:3000", "same-site", http.StatusForbidden},
		{"cross site with no Origin", http.MethodPost, "", "cross-site", http.StatusForbidden},
		{"older browser, Origin is another host", http.MethodPost, "https://evil.example", "", http.StatusForbidden},
		{"older browser, Origin is another port", http.MethodPost, "http://localhost:3000", "", http.StatusForbidden},
		{"older browser, sandboxed page", http.MethodPost, "null", "", http.StatusForbidden},
		{"older browser, Origin is the Host", http.MethodPost, "http://localhost:7103", "", http.StatusOK},
		{"cross site GET is a safe method", http.MethodGet, "https://evil.example", "cross-site", http.StatusOK},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			r := httptest.NewRequest(test.method, "/x", strings.NewReader("{}"))
			r.Host = "localhost:7103"
			if test.origin != "" {
				r.Header.Set("Origin", test.origin)
			}
			if test.secFetchSite != "" {
				r.Header.Set("Sec-Fetch-Site", test.secFetchSite)
			}
			w := httptest.NewRecorder()
			router.ServeHTTP(w, r)
			if w.Code != test.want {
				t.Fatalf("got status %d and body %q, want status %d", w.Code, w.Body.String(), test.want)
			}
			if test.want == http.StatusForbidden && !strings.Contains(w.Body.String(), "cross-origin request rejected") {
				t.Fatalf("expected the cross-origin error, got %q", w.Body.String())
			}
		})
	}
}
