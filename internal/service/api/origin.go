package api

import (
	"log/slog"
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/turbot/flowpipe/internal/service/api/common"
	"github.com/turbot/pipe-fittings/v2/perr"
)

// crossOriginMiddleware rejects a request that changes state (not GET, HEAD or OPTIONS) and that a browser sends
// from a page on another origin. Browsers let any page send a simple POST to any server (CSRF), so without this check
// a page that a user visits could run their pipelines. The CLI, curl and servers send no Origin or Sec-Fetch-Site
// header, so the check does not affect them.
func crossOriginMiddleware() gin.HandlerFunc {
	protection := http.NewCrossOriginProtection()
	return func(c *gin.Context) {
		if err := protection.Check(c.Request); err != nil {
			slog.Warn("rejected a cross-origin request", "method", c.Request.Method, "path", c.Request.URL.Path, "origin", c.Request.Header.Get("Origin"), "sec_fetch_site", c.Request.Header.Get("Sec-Fetch-Site"), "host", c.Request.Host)
			common.AbortWithError(c, perr.ForbiddenWithMessage("cross-origin request rejected: the control API does not accept requests from web pages on other sites"))
			return
		}
		c.Next()
	}
}
