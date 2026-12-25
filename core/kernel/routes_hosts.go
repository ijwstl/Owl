package kernel

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/hosts"
)

func registerHostRoutes(v1 *gin.RouterGroup, svc *Services) {
	// Cross-platform safe directory browser (accessible both locally and via remote host proxy).
	v1.GET("/system/browse-dirs", func(c *gin.Context) {
		res, err := svc.Hosts.BrowseDirectories(c.Query("path"))
		if err != nil {
			respondServiceError(c, err)
			return
		}
		c.JSON(http.StatusOK, res)
	})

	h := v1.Group("/hosts")
	{
		h.GET("/local-server", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Hosts.GetLocalServerStatus(c.Request.Context()))
		})

		h.PUT("/local-server", func(c *gin.Context) {
			var cfg hosts.LocalServerConfig
			if err := bindJSON(c, &cfg, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			st, err := svc.Hosts.UpdateLocalServer(c.Request.Context(), cfg)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, st)
		})

		h.POST("/local-server/rotate-token", func(c *gin.Context) {
			st, err := svc.Hosts.RotateLocalToken(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, st)
		})

		h.GET("", func(c *gin.Context) {
			list, err := svc.Hosts.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"hosts": list})
		})

		h.POST("", func(c *gin.Context) {
			var in hosts.CreateRemoteHostInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			view, err := svc.Hosts.Create(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, view)
		})

		h.GET("/:id", func(c *gin.Context) {
			view, err := svc.Hosts.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		h.PATCH("/:id", func(c *gin.Context) {
			var in hosts.UpdateRemoteHostInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			view, err := svc.Hosts.Update(c.Request.Context(), c.Param("id"), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		h.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Hosts.Delete(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"deleted": true})
		})

		h.POST("/:id/probe", func(c *gin.Context) {
			view, err := svc.Hosts.Probe(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})
	}
}

// parseHostProxyPath parses `/api/v1/hosts/{hostId}/api/v1{subPath}` directly in NewHTTPMiddleware
// so proxied REST, binary Range, multipart upload, and SSE streams bypass Gin path normalization.
func parseHostProxyPath(rawPath string) (hostID string, subPath string, ok bool) {
	const prefix = "/api/v1/hosts/"
	if !strings.HasPrefix(rawPath, prefix) {
		return "", "", false
	}
	rest := rawPath[len(prefix):]
	slashIdx := strings.IndexByte(rest, '/')
	if slashIdx <= 0 {
		return "", "", false
	}
	hostID = rest[:slashIdx]
	tail := rest[slashIdx:]
	const apiPrefix = "/api/v1"
	if tail == apiPrefix {
		return hostID, "/", true
	}
	if strings.HasPrefix(tail, apiPrefix+"/") {
		return hostID, tail[len(apiPrefix):], true
	}
	return "", "", false
}

func serveHostProxy(k *Kernel, w http.ResponseWriter, r *http.Request, hostID string, subPath string) {
	if k == nil || k.Hosts == nil {
		writeJSONError(w, http.StatusServiceUnavailable, "host manager unavailable")
		return
	}
	k.Hosts.ProxyHTTP(w, r, hostID, subPath)
}
