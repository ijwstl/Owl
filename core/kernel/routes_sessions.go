package kernel

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/session"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerSessionRoutes(v1 *gin.RouterGroup, svc *Services) {
	sessions := v1.Group("/sessions")
	{
		sessions.GET("", func(c *gin.Context) {
			filter := session.ListSessionsFilter{
				WorkspaceID:      strings.TrimSpace(c.Query("workspace_id")),
				IncludeSubagents: parseBoolQuery(c.Query("include_subagents")),
				Limit:            parseIntQuery(c.Query("limit")),
			}
			list, err := svc.Sessions.List(c.Request.Context(), filter)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		sessions.GET("/search", func(c *gin.Context) {
			hits, err := svc.Sessions.Search(
				c.Request.Context(),
				c.Query("q"),
				parseIntQuery(c.Query("limit")),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, hits)
		})

		sessions.POST("", func(c *gin.Context) {
			var in session.CreateSessionInput
			if err := bindJSON(c, &in, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sess, err := svc.Sessions.Create(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, sess)
		})

		sessions.GET("/:id", func(c *gin.Context) {
			sess, err := svc.Sessions.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, sess)
		})

		sessions.PATCH("/:id", func(c *gin.Context) {
			var body struct {
				Title          *string                    `json:"title"`
				Incognito      *bool                      `json:"incognito"`
				ModelOverride  *string                    `json:"model_override"`
				ThinkingEffort *string                    `json:"thinking_effort"`
				ApprovalPolicy *sdk.SessionApprovalPolicy `json:"approval_policy"`
				RuntimeID      *string                    `json:"runtime_id"`
				Pinned         *bool                      `json:"pinned"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			ctx := c.Request.Context()
			if body.Title != nil {
				if err := svc.Sessions.UpdateTitle(ctx, sessID, *body.Title); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			if body.Incognito != nil {
				if err := svc.Sessions.SetIncognito(ctx, sessID, *body.Incognito); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			if body.ModelOverride != nil && body.ThinkingEffort != nil {
				if err := svc.Sessions.SetModelAndThinkingEffort(ctx, sessID, *body.ModelOverride, *body.ThinkingEffort); err != nil {
					respondServiceError(c, err)
					return
				}
			} else if body.ModelOverride != nil {
				if err := svc.Sessions.SetModelOverride(ctx, sessID, *body.ModelOverride); err != nil {
					respondServiceError(c, err)
					return
				}
			} else if body.ThinkingEffort != nil {
				if err := svc.Sessions.SetThinkingEffort(ctx, sessID, *body.ThinkingEffort); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			if body.ApprovalPolicy != nil {
				if err := svc.Sessions.SetApprovalPolicy(ctx, sessID, *body.ApprovalPolicy); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			if body.RuntimeID != nil {
				if err := svc.Sessions.SetRuntimeID(ctx, sessID, *body.RuntimeID); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			if body.Pinned != nil {
				if err := svc.Sessions.SetPinned(ctx, sessID, *body.Pinned); err != nil {
					respondServiceError(c, err)
					return
				}
			}
			sess, err := svc.Sessions.Get(ctx, sessID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, sess)
		})

		setRuntime := func(c *gin.Context) {
			var body struct {
				RuntimeID string `json:"runtime_id"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.SetRuntimeID(c.Request.Context(), sessID, body.RuntimeID); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/runtime", setRuntime)
		sessions.PUT("/:id/runtime", setRuntime)

		sessions.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Sessions.Delete(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		sessions.GET("/:id/children", func(c *gin.Context) {
			children, err := svc.Sessions.ListChildSessions(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, children)
		})

		updateTitle := func(c *gin.Context) {
			var body struct {
				Title string `json:"title"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.UpdateTitle(c.Request.Context(), sessID, body.Title); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/title", updateTitle)
		sessions.PUT("/:id/title", updateTitle)

		setIncognito := func(c *gin.Context) {
			var body struct {
				Incognito bool `json:"incognito"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.SetIncognito(c.Request.Context(), sessID, body.Incognito); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/incognito", setIncognito)
		sessions.PUT("/:id/incognito", setIncognito)

		setModelOverride := func(c *gin.Context) {
			var body struct {
				ModelOverride  string  `json:"model_override"`
				ThinkingEffort *string `json:"thinking_effort"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			var err error
			if body.ThinkingEffort != nil {
				err = svc.Sessions.SetModelAndThinkingEffort(c.Request.Context(), sessID, body.ModelOverride, *body.ThinkingEffort)
			} else {
				err = svc.Sessions.SetModelOverride(c.Request.Context(), sessID, body.ModelOverride)
			}
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/model", setModelOverride)
		sessions.PUT("/:id/model", setModelOverride)

		setThinkingEffort := func(c *gin.Context) {
			var body struct {
				ThinkingEffort string `json:"thinking_effort"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.SetThinkingEffort(c.Request.Context(), sessID, body.ThinkingEffort); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/thinking-effort", setThinkingEffort)
		sessions.PUT("/:id/thinking-effort", setThinkingEffort)

		setApprovalPolicy := func(c *gin.Context) {
			var body struct {
				ApprovalPolicy sdk.SessionApprovalPolicy `json:"approval_policy"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.SetApprovalPolicy(c.Request.Context(), sessID, body.ApprovalPolicy); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/approval-policy", setApprovalPolicy)
		sessions.PUT("/:id/approval-policy", setApprovalPolicy)

		setPinned := func(c *gin.Context) {
			var body struct {
				Pinned bool `json:"pinned"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sessID := c.Param("id")
			if err := svc.Sessions.SetPinned(c.Request.Context(), sessID, body.Pinned); err != nil {
				respondServiceError(c, err)
				return
			}
			if sess, err := svc.Sessions.Get(c.Request.Context(), sessID); err == nil {
				c.JSON(http.StatusOK, sess)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		sessions.PATCH("/:id/pin", setPinned)
		sessions.PUT("/:id/pin", setPinned)

		sessions.POST("/:id/upgrade", func(c *gin.Context) {
			var body struct {
				WorkspaceID string `json:"workspace_id"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			sess, err := svc.Sessions.UpgradeToTask(c.Request.Context(), c.Param("id"), body.WorkspaceID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, sess)
		})

		sessions.POST("/:id/fork", func(c *gin.Context) {
			var body struct {
				UpToEventID string `json:"up_to_event_id"`
				Title       string `json:"title"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			forked, err := svc.Sessions.Fork(c.Request.Context(), c.Param("id"), body.UpToEventID, body.Title)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, forked)
		})

		sessions.POST("/:id/rewind", func(c *gin.Context) {
			var body struct {
				EventID string `json:"event_id"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Sessions.Rewind(c.Request.Context(), c.Param("id"), body.EventID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"ok":               true,
				"session":          res.Session,
				"restored_content": res.RestoredContent,
				"deleted_count":    res.DeletedCount,
			})
		})

		sessions.GET("/:id/events", func(c *gin.Context) {
			events, err := svc.Sessions.ListEvents(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, events)
		})

		sessions.POST("/:id/messages", func(c *gin.Context) {
			var body struct {
				Content string `json:"content"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Sessions.SendMessage(c.Request.Context(), c.Param("id"), body.Content)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		sessions.POST("/:id/cancel", func(c *gin.Context) {
			if err := svc.Sessions.Cancel(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		promptPreview := func(c *gin.Context) {
			prompt, err := svc.Sessions.PreviewSystemPrompt(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, prompt)
		}
		sessions.GET("/:id/prompt", promptPreview)
		sessions.GET("/:id/prompt-preview", promptPreview)

		sessions.GET("/:id/stats", func(c *gin.Context) {
			stats, err := svc.Sessions.GetStats(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, stats)
		})

		sessions.GET("/:id/capabilities", func(c *gin.Context) {
			caps, err := svc.Sessions.GetCapabilities(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, caps)
		})

		sessions.GET("/:id/jobs", func(c *gin.Context) {
			list, err := svc.Jobs.ListBySession(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		sessions.GET("/:id/export", func(c *gin.Context) {
			format := strings.ToLower(strings.TrimSpace(c.Query("format")))
			if format == "jsonl" {
				content, err := svc.Sessions.ExportJSONL(c.Request.Context(), c.Param("id"))
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.Data(http.StatusOK, "application/x-ndjson; charset=utf-8", []byte(content))
				return
			}
			content, err := svc.Sessions.ExportMarkdown(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(content))
		})

		sessions.GET("/:id/export/jsonl", func(c *gin.Context) {
			content, err := svc.Sessions.ExportJSONL(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if parseBoolQuery(c.Query("raw")) {
				c.Data(http.StatusOK, "application/x-ndjson; charset=utf-8", []byte(content))
				return
			}
			c.JSON(http.StatusOK, gin.H{"format": "jsonl", "content": content})
		})

		sessions.GET("/:id/export/markdown", func(c *gin.Context) {
			content, err := svc.Sessions.ExportMarkdown(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if parseBoolQuery(c.Query("raw")) {
				c.Data(http.StatusOK, "text/markdown; charset=utf-8", []byte(content))
				return
			}
			c.JSON(http.StatusOK, gin.H{"format": "markdown", "content": content})
		})
	}
}
