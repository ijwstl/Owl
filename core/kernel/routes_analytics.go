package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
)

func registerAnalyticsRoutes(v1 *gin.RouterGroup, svc *Services) {
	analytics := v1.Group("/analytics")
	{
		analytics.GET("/usage", func(c *gin.Context) {
			summary, err := svc.Analytics.GetUsageSummary(c.Request.Context(), c.Query("range"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, summary)
		})

		analytics.GET("/tray", func(c *gin.Context) {
			snap, err := svc.Analytics.GetTraySnapshot(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, snap)
		})
	}
}
