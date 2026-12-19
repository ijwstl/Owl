package kernel

import (
	"net/http"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/terminal"
)

func registerTerminalRoutes(v1 *gin.RouterGroup, svc *Services) {
	terms := v1.Group("/terminals")
	{
		terms.GET("", func(c *gin.Context) {
			includeOut := c.Query("include_output") == "1" || c.Query("include_output") == "true"
			c.JSON(http.StatusOK, svc.Terminals.List(includeOut))
		})

		terms.POST("", func(c *gin.Context) {
			var body terminal.CreateInput
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			meta, err := svc.Terminals.Create(c.Request.Context(), body)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, meta)
		})

		terms.GET("/:id", func(c *gin.Context) {
			meta, err := svc.Terminals.Get(c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, meta)
		})

		terms.POST("/:id/input", func(c *gin.Context) {
			var body struct {
				Data string `json:"data"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Terminals.Write(c.Param("id"), body.Data); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		terms.POST("/:id/resize", func(c *gin.Context) {
			var body struct {
				Cols int `json:"cols"`
				Rows int `json:"rows"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Terminals.Resize(c.Param("id"), body.Cols, body.Rows); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		terms.POST("/:id/interrupt", func(c *gin.Context) {
			if err := svc.Terminals.Interrupt(c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		terms.POST("/:id/clear", func(c *gin.Context) {
			if err := svc.Terminals.Clear(c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		terms.POST("/:id/complete", func(c *gin.Context) {
			var body struct {
				Line string `json:"line"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Terminals.Complete(c.Param("id"), body.Line)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		terms.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Terminals.Close(c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})
	}
}
