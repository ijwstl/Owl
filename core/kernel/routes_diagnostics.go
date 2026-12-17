package kernel

import (
	"net/http"
	"os"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/config"
	"github.com/owl-agent/owl/core/logging"
)

func registerDiagnosticsAndPluginRoutes(v1 *gin.RouterGroup, svc *Services) {
	diag := v1.Group("/diagnostics")
	{
		diag.POST("/config/export", func(c *gin.Context) {
			var body struct {
				IncludeSecrets bool   `json:"include_secrets"`
				Passphrase     string `json:"passphrase"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			bundle, err := svc.Diagnostics.ExportConfigBundle(config.ExportOptions{
				IncludeSecrets: body.IncludeSecrets,
				Passphrase:     body.Passphrase,
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"bundle": bundle})
		})

		previewImport := func(c *gin.Context) {
			var body struct {
				Bundle string `json:"bundle"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			diff, err := svc.Diagnostics.PreviewImportConfig(body.Bundle)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, diff)
		}
		diag.POST("/config/import/preview", previewImport)
		diag.POST("/config/preview-import", previewImport)

		diag.POST("/config/import", func(c *gin.Context) {
			var body struct {
				Bundle     string `json:"bundle"`
				Passphrase string `json:"passphrase"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Diagnostics.ImportConfigBundle(c.Request.Context(), body.Bundle, config.ImportOptions{
				Passphrase: body.Passphrase,
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		diag.GET("/logs", func(c *gin.Context) {
			entries, err := svc.Diagnostics.ReadRecentLogs(logging.LogFilter{
				Level:     c.Query("level"),
				Component: c.Query("component"),
				SessionID: c.Query("session_id"),
				Query:     c.Query("query"),
				Limit:     parseIntQuery(c.Query("limit")),
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if entries == nil {
				entries = []logging.LogEntry{}
			}
			c.JSON(http.StatusOK, entries)
		})

		diag.POST("/zip", func(c *gin.Context) {
			var body struct {
				DestPath string `json:"dest_path"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			outPath, err := svc.Diagnostics.ExportDiagnosticsZip(body.DestPath)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"path": outPath})
		})

		diag.POST("/save-zip", func(c *gin.Context) {
			var body struct {
				Title    string `json:"title"`
				Filename string `json:"filename"`
			}
			if err := bindJSON(c, &body, true); err != nil {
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
			filename := strings.TrimSpace(body.Filename)
			if filename == "" {
				filename = "owl-diagnostics.zip"
			}
			destPath, err := svc.App.PickSaveFile(c.Request.Context(), body.Title, filename)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if strings.TrimSpace(destPath) == "" {
				c.JSON(http.StatusOK, gin.H{
					"saved":     false,
					"cancelled": true,
					"path":      "",
				})
				return
			}
			outPath, err := svc.Diagnostics.ExportDiagnosticsZip(destPath)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"saved":     true,
				"cancelled": false,
				"path":      outPath,
			})
		})

		diag.POST("/export-zip", func(c *gin.Context) {
			tmpFile, err := os.CreateTemp("", "owl-diagnostics-*.zip")
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			tmpPath := tmpFile.Name()
			_ = tmpFile.Close()
			defer func() { _ = os.Remove(tmpPath) }()

			outPath, err := svc.Diagnostics.ExportDiagnosticsZip(tmpPath)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			raw, err := os.ReadFile(outPath)
			if err != nil {
				c.JSON(http.StatusInternalServerError, gin.H{"error": err.Error()})
				return
			}
			c.Header("Content-Disposition", `attachment; filename="owl-diagnostics.zip"`)
			c.Data(http.StatusOK, "application/zip", raw)
		})

		diag.GET("/audit", func(c *gin.Context) {
			logs, err := svc.Diagnostics.ListAuditLogs(parseIntQuery(c.Query("limit")))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, logs)
		})
	}

	plugins := v1.Group("/plugins")
	{
		plugins.GET("/slots", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListSlotSpecs())
		})
		plugins.GET("/builtins", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Plugins.ListBuiltinPlugins())
		})
	}
}
