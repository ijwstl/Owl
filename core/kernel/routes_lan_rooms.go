package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/lanroom"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerLANRoomRoutes(v1 *gin.RouterGroup, svc *Services) {
	// Unified local user profile endpoints
	user := v1.Group("/user")
	{
		user.GET("/profile", func(c *gin.Context) {
			profile, err := svc.Users.GetProfile(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, profile)
		})

		user.PUT("/profile", func(c *gin.Context) {
			var body sdk.UserProfile
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			updated, err := svc.Users.UpdateProfile(c.Request.Context(), body)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		})
	}

	// LAN Multi-Owl Group Rooms
	rooms := v1.Group("/lan-rooms")
	{
		rooms.GET("", func(c *gin.Context) {
			list, err := svc.LANRooms.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		rooms.POST("", func(c *gin.Context) {
			var in lanroom.CreateRoomInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.Create(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, detail)
		})

		rooms.POST("/join", func(c *gin.Context) {
			var in lanroom.JoinRoomInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.Join(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, detail)
		})

		rooms.GET("/by-session/:sessionId", func(c *gin.Context) {
			detail, err := svc.LANRooms.GetBySession(c.Request.Context(), c.Param("sessionId"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.GET("/:id", func(c *gin.Context) {
			detail, err := svc.LANRooms.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		updatePolicy := func(c *gin.Context) {
			var body struct {
				ApprovalPolicy string `json:"approval_policy"`
				MaxAutoHops    *int   `json:"max_auto_hops,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.UpdatePolicy(c.Request.Context(), c.Param("id"), body.ApprovalPolicy, body.MaxAutoHops)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		}
		rooms.PATCH("/:id/policy", updatePolicy)
		rooms.PUT("/:id/policy", updatePolicy)

		rooms.POST("/:id/dissolve", func(c *gin.Context) {
			var body struct {
				Reason string `json:"reason,omitempty"`
			}
			_ = bindJSON(c, &body, true)
			detail, err := svc.LANRooms.Dissolve(c.Request.Context(), c.Param("id"), body.Reason)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.POST("/:id/leave", func(c *gin.Context) {
			detail, err := svc.LANRooms.Leave(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.POST("/:id/messages", func(c *gin.Context) {
			var body struct {
				Content     string                   `json:"content"`
				Attachments []lanroom.RoomAttachment `json:"attachments,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.LANRooms.PostMessage(c.Request.Context(), c.Param("id"), body.Content, body.Attachments); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		rooms.POST("/:id/drafts/:draftId/send", func(c *gin.Context) {
			var body struct {
				Content string `json:"content,omitempty"`
			}
			_ = bindJSON(c, &body, true)
			if err := svc.LANRooms.SendDraft(c.Request.Context(), c.Param("id"), c.Param("draftId"), body.Content); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		rooms.DELETE("/:id/drafts/:draftId", func(c *gin.Context) {
			if err := svc.LANRooms.DiscardDraft(c.Request.Context(), c.Param("id"), c.Param("draftId")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		rooms.POST("/:id/tasks/:taskId/decide", func(c *gin.Context) {
			var body struct {
				Approve bool `json:"approve"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.LANRooms.DecideTask(c.Request.Context(), c.Param("id"), c.Param("taskId"), body.Approve); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
	}
}
