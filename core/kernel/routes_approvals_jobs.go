package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/approval"
)

func registerApprovalAndJobRoutes(v1 *gin.RouterGroup, svc *Services) {
	approvals := v1.Group("/approvals")
	{
		approvals.GET("", func(c *gin.Context) {
			list, err := svc.Approvals.ListPending(c.Request.Context(), c.Query("session_id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		approvals.GET("/:id", func(c *gin.Context) {
			rec, err := svc.Approvals.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		approvals.POST("/:id/resolve", func(c *gin.Context) {
			var in approval.ResolveInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			in.ApprovalID = c.Param("id")
			rec, err := svc.Approvals.Resolve(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})
	}

	jobs := v1.Group("/jobs")
	{
		jobs.GET("", func(c *gin.Context) {
			list, err := svc.Jobs.ListBySession(c.Request.Context(), c.Query("session_id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		jobs.GET("/:id", func(c *gin.Context) {
			job, err := svc.Jobs.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, job)
		})

		jobLog := func(c *gin.Context) {
			maxBytes := parseIntQuery(c.Query("max_bytes"))
			tail, err := svc.Jobs.ReadLogTail(c.Request.Context(), c.Param("id"), maxBytes)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"job_id":  c.Param("id"),
				"log":     tail,
				"content": tail,
			})
		}
		jobs.GET("/:id/logs", jobLog)
		jobs.GET("/:id/log", jobLog)

		setNotifyMode := func(c *gin.Context) {
			var body struct {
				NotifyMode string `json:"notify_mode"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			jobID := c.Param("id")
			if err := svc.Jobs.SetNotifyMode(c.Request.Context(), jobID, body.NotifyMode); err != nil {
				respondServiceError(c, err)
				return
			}
			if job, err := svc.Jobs.Get(c.Request.Context(), jobID); err == nil {
				c.JSON(http.StatusOK, job)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		jobs.PATCH("/:id/notify-mode", setNotifyMode)
		jobs.PUT("/:id/notify-mode", setNotifyMode)

		jobs.POST("/:id/kill", func(c *gin.Context) {
			if err := svc.Jobs.Kill(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		jobs.POST("/:id/promote-decision", func(c *gin.Context) {
			var body struct {
				Action    string `json:"action"`
				ExtendSec int    `json:"extend_sec,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			jobID := c.Param("id")
			if err := svc.Jobs.DecidePromotion(jobID, body.Action, body.ExtendSec); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "job_id": jobID, "action": body.Action})
		})
	}
}
