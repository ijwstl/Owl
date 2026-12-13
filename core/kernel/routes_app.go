package kernel

import (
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
	}
}
