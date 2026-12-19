package kernel

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/channel"
)

func registerChannelRoutes(v1 *gin.RouterGroup, svc *Services) {
	channels := v1.Group("/channels")
	{
		channels.GET("", func(c *gin.Context) {
			list, err := svc.Channels.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		channels.GET("/:key", func(c *gin.Context) {
			view, err := svc.Channels.Get(c.Request.Context(), c.Param("key"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		channels.PUT("/:key", func(c *gin.Context) {
			var body channel.UpdateChannelInput
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			view, err := svc.Channels.Update(c.Request.Context(), c.Param("key"), body)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		channels.POST("/:key/start", func(c *gin.Context) {
			view, err := svc.Channels.Start(c.Request.Context(), c.Param("key"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		channels.POST("/:key/stop", func(c *gin.Context) {
			view, err := svc.Channels.Stop(c.Request.Context(), c.Param("key"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		channels.POST("/:key/test", func(c *gin.Context) {
			var body channel.TestChannelInput
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Channels.Test(c.Request.Context(), c.Param("key"), body)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		channels.GET("/:key/bindings", func(c *gin.Context) {
			list, err := svc.Channels.ListBindings(c.Request.Context(), c.Param("key"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		channels.DELETE("/:key/bindings", func(c *gin.Context) {
			externalChatID := strings.TrimSpace(c.Query("external_chat_id"))
			if externalChatID == "" {
				c.JSON(http.StatusBadRequest, gin.H{"error": "external_chat_id query parameter is required"})
				return
			}
			if err := svc.Channels.DeleteBinding(c.Request.Context(), c.Param("key"), externalChatID); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
	}
}
