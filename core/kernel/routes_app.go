package kernel

import (
	"encoding/base64"
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
)

func registerAppRoutes(v1 *gin.RouterGroup, svc *Services) {
	app := v1.Group("/app")
	{
		app.GET("/info", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.App.GetAppInfo())
		})
	}

	cfg := v1.Group("/config")
	{
		cfg.GET("", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.App.GetEffectiveConfig())
		})
		updateCfg := func(c *gin.Context) {
			var patch map[string]any
			if err := bindJSON(c, &patch, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			eff, err := svc.App.UpdateConfig(c.Request.Context(), patch)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, eff)
		}
		cfg.PATCH("", updateCfg)
		cfg.PUT("", updateCfg)
	}

	sys := v1.Group("/system")
	{
		sys.POST("/pick-directories", func(c *gin.Context) {
			var body struct {
				Title    string `json:"title"`
				Multiple bool   `json:"multiple"`
			}
			body.Multiple = true
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			paths, err := svc.App.PickDirectories(c.Request.Context(), body.Title, body.Multiple)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"paths": paths})
		})

		sys.POST("/pick-files", func(c *gin.Context) {
			var body struct {
				Title    string `json:"title"`
				Multiple bool   `json:"multiple"`
			}
			body.Multiple = true
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			paths, err := svc.App.PickFiles(c.Request.Context(), body.Title, body.Multiple)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"paths": paths})
		})

		sys.POST("/save-file", func(c *gin.Context) {
			var body struct {
				Title         string `json:"title"`
				Filename      string `json:"filename"`
				Content       string `json:"content"`
				ContentBase64 string `json:"content_base64"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if !svc.App.HasSaveFileDialog() {
				c.JSON(http.StatusNotImplemented, gin.H{
					"error":    "native save file dialog is not available",
					"fallback": true,
				})
				return
			}
			var data []byte
			if strings.TrimSpace(body.ContentBase64) != "" {
				decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.ContentBase64))
				if err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": "invalid content_base64: " + err.Error()})
					return
				}
				data = decoded
			} else {
				data = []byte(body.Content)
			}
			destPath, cancelled, err := svc.App.SaveExportFile(c.Request.Context(), body.Title, body.Filename, data)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"saved":     !cancelled && destPath != "",
				"cancelled": cancelled,
				"path":      destPath,
			})
		})

		sys.POST("/theme", func(c *gin.Context) {
			var body struct {
				Theme string `json:"theme"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			svc.App.SetWindowTheme(strings.TrimSpace(body.Theme))
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		sys.POST("/toggle-maximize", func(c *gin.Context) {
			svc.App.ToggleWindowMaximize()
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		sys.POST("/tray-action", func(c *gin.Context) {
			var body struct {
				Action string `json:"action"`
				Target string `json:"target,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			svc.App.DispatchTrayAction(body.Action, body.Target)
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		sys.POST("/open-devtools", func(c *gin.Context) {
			opened := svc.App.OpenDevTools()
			c.JSON(http.StatusOK, gin.H{"ok": true, "opened": opened})
		})
	}
}
