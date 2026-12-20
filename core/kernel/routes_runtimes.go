package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerRuntimeRoutes(v1 *gin.RouterGroup, svc *Services) {
	runtimes := v1.Group("/runtimes")
	{
		runtimes.GET("", func(c *gin.Context) {
			list, err := svc.Runtimes.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		runtimes.POST("", func(c *gin.Context) {
			var cfg sdk.AgentRuntimeConfig
			if err := bindJSON(c, &cfg, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			created, err := svc.Runtimes.Create(c.Request.Context(), cfg)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, created)
		})

		runtimes.GET("/:id", func(c *gin.Context) {
			rt, err := svc.Runtimes.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rt)
		})

		runtimes.PUT("/:id", func(c *gin.Context) {
			var cfg sdk.AgentRuntimeConfig
			if err := bindJSON(c, &cfg, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			updated, err := svc.Runtimes.Update(c.Request.Context(), c.Param("id"), cfg)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		})

		runtimes.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Runtimes.Delete(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		runtimes.POST("/:id/probe", func(c *gin.Context) {
			res, err := svc.Runtimes.Probe(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
	}
}
