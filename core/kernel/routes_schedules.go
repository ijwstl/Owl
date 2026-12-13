package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/schedule"
)

func registerScheduleRoutes(v1 *gin.RouterGroup, svc *Services) {
	schedules := v1.Group("/schedules")
	{
		schedules.GET("", func(c *gin.Context) {
			list, err := svc.Schedules.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		schedules.POST("", func(c *gin.Context) {
			var in schedule.CreateTaskInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			created, err := svc.Schedules.Create(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, created)
		})

		schedules.GET("/:id", func(c *gin.Context) {
			task, err := svc.Schedules.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, task)
		})

		updateSchedule := func(c *gin.Context) {
			var in schedule.UpdateTaskInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			updated, err := svc.Schedules.Update(c.Request.Context(), c.Param("id"), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		}
		schedules.PUT("/:id", updateSchedule)
		schedules.PATCH("/:id", updateSchedule)

		setEnabled := func(c *gin.Context) {
			var body struct {
				Enabled bool `json:"enabled"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			updated, err := svc.Schedules.SetEnabled(c.Request.Context(), c.Param("id"), body.Enabled)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		}
		schedules.PATCH("/:id/enabled", setEnabled)
		schedules.PUT("/:id/enabled", setEnabled)

		schedules.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Schedules.Delete(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})

		schedules.POST("/:id/run", func(c *gin.Context) {
			run, err := svc.Schedules.RunNow(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, run)
		})

		schedules.GET("/:id/runs", func(c *gin.Context) {
			runs, err := svc.Schedules.ListRuns(c.Request.Context(), c.Param("id"), parseIntQuery(c.Query("limit")))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, runs)
		})
	}
}
