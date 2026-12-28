package kernel

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"

	"github.com/coder/websocket"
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

	// Multi-seat Project-Anchored Group Rooms (v2)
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

		// Phase 6 authenticated remote auto-join endpoint (single-hop only).
		rooms.POST("/managed-join", func(c *gin.Context) {
			var in lanroom.ManagedJoinInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.LANRooms.ManagedJoin(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		// Phase 6 outbound WebSocket tunnel upgrade endpoint (when controller firewall blocks inbound LAN dials).
		rooms.GET("/:id/ws-tunnel", func(c *gin.Context) {
			conn, err := websocket.Accept(c.Writer, c.Request, &websocket.AcceptOptions{
				InsecureSkipVerify: true,
			})
			if err != nil {
				return
			}
			if err := svc.LANRooms.AcceptManagedWSTunnel(c.Param("id"), conn); err != nil {
				_ = conn.Close(websocket.StatusPolicyViolation, err.Error())
				return
			}
			// Keep handler alive while the client's tunnel goroutine owns the WebSocket connection.
			<-c.Request.Context().Done()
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

		rooms.POST("/:id/upgrade-lan", func(c *gin.Context) {
			var body struct {
				ListenAddr    string `json:"listen_addr,omitempty"`
				AdvertiseHost string `json:"advertise_host,omitempty"`
			}
			_ = bindJSON(c, &body, true)
			detail, err := svc.LANRooms.UpgradeToLAN(c.Request.Context(), c.Param("id"), body.ListenAddr, body.AdvertiseHost)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.POST("/:id/downgrade-local", func(c *gin.Context) {
			detail, err := svc.LANRooms.DowngradeToLocal(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.POST("/:id/managed-hosts", func(c *gin.Context) {
			var spec lanroom.ManagedHostInviteSpec
			if err := bindJSON(c, &spec, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.AttachManagedHost(c.Request.Context(), c.Param("id"), spec)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.PUT("/:id/managed-hosts/policy", func(c *gin.Context) {
			var body struct {
				ApprovalPolicy string `json:"approval_policy"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.SetManagedFleetPolicy(c.Request.Context(), c.Param("id"), body.ApprovalPolicy)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		// Multi-seat CRUD, stop, and private execution trace
		rooms.POST("/:id/seats", func(c *gin.Context) {
			var spec lanroom.SeatCreateSpec
			if err := bindJSON(c, &spec, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.AddLocalSeat(c.Request.Context(), c.Param("id"), spec)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, detail)
		})

		rooms.PATCH("/:id/seats/:seatId", func(c *gin.Context) {
			var in lanroom.SeatUpdateInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.UpdateSeat(c.Request.Context(), c.Param("id"), c.Param("seatId"), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.DELETE("/:id/seats/:seatId", func(c *gin.Context) {
			detail, err := svc.LANRooms.RemoveSeat(c.Request.Context(), c.Param("id"), c.Param("seatId"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		rooms.POST("/:id/seats/:seatId/stop", func(c *gin.Context) {
			if err := svc.LANRooms.StopSeat(c.Request.Context(), c.Param("id"), c.Param("seatId")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		rooms.GET("/:id/seats/:seatId/trace", func(c *gin.Context) {
			evs, err := svc.LANRooms.GetSeatTraceEvents(c.Request.Context(), c.Param("id"), c.Param("seatId"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"events": evs})
		})

		// Pinned Board (SSOT) with optimistic locking
		rooms.POST("/:id/board", func(c *gin.Context) {
			var req lanroom.BoardMutatePayload
			if err := bindJSON(c, &req, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.LANRooms.MutateBoard(c.Request.Context(), c.Param("id"), req)
			if errors.Is(err, lanroom.ErrBoardRevConflict) {
				c.JSON(http.StatusConflict, res)
				return
			}
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		rooms.POST("/:id/board/pin", func(c *gin.Context) {
			var body struct {
				Seq              int64  `json:"seq"`
				Category         string `json:"category,omitempty"`
				Title            string `json:"title,omitempty"`
				ExpectedBoardRev int64  `json:"expected_board_rev,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.LANRooms.PinMessageToBoard(c.Request.Context(), c.Param("id"), body.Seq, body.Category, body.Title, body.ExpectedBoardRev)
			if errors.Is(err, lanroom.ErrBoardRevConflict) {
				c.JSON(http.StatusConflict, res)
				return
			}
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		// Reversible Topics (Create with confirmation + Restore/Undo)
		rooms.POST("/:id/topics", func(c *gin.Context) {
			var body struct {
				Title string `json:"title"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.CreateTopic(c.Request.Context(), c.Param("id"), body.Title)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, detail)
		})

		rooms.POST("/:id/topics/restore", func(c *gin.Context) {
			var body struct {
				TargetTopicID string `json:"target_topic_id,omitempty"`
			}
			_ = bindJSON(c, &body, true)
			detail, err := svc.LANRooms.RestoreTopic(c.Request.Context(), c.Param("id"), body.TargetTopicID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, detail)
		})

		// Global Freeze Auto-Hops (non-destructive routing pause)
		rooms.PUT("/:id/auto-hops-paused", func(c *gin.Context) {
			var body struct {
				Paused bool `json:"paused"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			detail, err := svc.LANRooms.SetAutoHopsPaused(c.Request.Context(), c.Param("id"), body.Paused)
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
			const maxRoomMsgBodyBytes = 22 * 1024 * 1024
			raw, err := io.ReadAll(io.LimitReader(c.Request.Body, maxRoomMsgBodyBytes+1))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if len(raw) > maxRoomMsgBodyBytes {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "message payload exceeds 22MB limit"})
				return
			}
			var body struct {
				Content     string                   `json:"content"`
				Attachments []lanroom.RoomAttachment `json:"attachments,omitempty"`
			}
			if err := json.Unmarshal(raw, &body); err != nil {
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
