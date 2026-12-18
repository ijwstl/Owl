package kernel

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func registerPluginRoutes(v1 *gin.RouterGroup, svc *Services) {
	plugins := v1.Group("/plugins")
	{
		plugins.GET("", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListInstalled())
		})

		plugins.GET("/slots", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListSlotSpecs())
		})

		plugins.GET("/active-slots", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ActiveSlots())
		})

		plugins.GET("/themes", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ActiveThemes())
		})

		plugins.GET("/builtins", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListBuiltinPlugins())
		})

		plugins.GET("/demos", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListDemoCatalog())
		})

		plugins.POST("/install-dir", func(c *gin.Context) {
			var body struct {
				Path string `json:"path"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			rec, err := svc.Plugins.InstallFromDirectory(c.Request.Context(), body.Path)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, rec)
		})

		plugins.POST("/install-zip", func(c *gin.Context) {
			var body struct {
				ZipBase64 string `json:"zip_base64"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ZipBase64))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid zip_base64: " + err.Error()})
				return
			}
			rec, err := svc.Plugins.InstallFromZip(c.Request.Context(), raw)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, rec)
		})

		plugins.POST("/install-demo", func(c *gin.Context) {
			var body struct {
				DemoID string `json:"demo_id"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			rec, err := svc.Plugins.InstallDemo(c.Request.Context(), body.DemoID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, rec)
		})

		plugins.GET("/:id", func(c *gin.Context) {
			rec, err := svc.Plugins.GetInstalled(c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		plugins.POST("/:id/enable", func(c *gin.Context) {
			rec, err := svc.Plugins.Enable(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		plugins.POST("/:id/disable", func(c *gin.Context) {
			rec, err := svc.Plugins.Disable(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		plugins.POST("/:id/restart", func(c *gin.Context) {
			rec, err := svc.Plugins.Restart(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		plugins.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Plugins.Uninstall(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		plugins.PATCH("/:id/config", func(c *gin.Context) {
			var body struct {
				Config map[string]any `json:"config"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			rec, err := svc.Plugins.UpdateConfig(c.Request.Context(), c.Param("id"), body.Config)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		plugins.POST("/:id/command", func(c *gin.Context) {
			var body struct {
				Command string         `json:"command"`
				Payload map[string]any `json:"payload,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Plugins.InvokeCommand(c.Request.Context(), c.Param("id"), body.Command, body.Payload)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "result": res})
		})

		plugins.POST("/:id/sdk", func(c *gin.Context) {
			var body struct {
				Method string         `json:"method"`
				Params map[string]any `json:"params,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Plugins.HandleAgentSDKCall(c.Request.Context(), c.Param("id"), body.Method, body.Params)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "result": res})
		})

		plugins.GET("/:id/kv", func(c *gin.Context) {
			entries, err := svc.Plugins.ListKV(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, entries)
		})
	}
}
