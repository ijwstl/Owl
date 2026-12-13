package kernel

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerMemoryAndRetrievalRoutes(v1 *gin.RouterGroup, svc *Services) {
	mem := v1.Group("/memory")
	{
		mem.GET("/agents", func(c *gin.Context) {
			content, err := svc.Memory.ReadGlobalAgents()
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"content": content,
				"tokens":  svc.Memory.EstimateTokens(content),
			})
		})

		mem.PUT("/agents", func(c *gin.Context) {
			var body struct {
				Content string `json:"content"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Memory.SaveGlobalAgents(body.Content); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"ok":      true,
				"content": body.Content,
				"tokens":  svc.Memory.EstimateTokens(body.Content),
			})
		})

		mem.GET("/core", func(c *gin.Context) {
			scope := c.Query("scope")
			wsID := c.Query("workspace_id")
			content, err := svc.Memory.ReadCoreMemory(c.Request.Context(), scope, wsID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"scope":        scope,
				"workspace_id": wsID,
				"content":      content,
				"tokens":       svc.Memory.EstimateTokens(content),
			})
		})

		mem.PUT("/core", func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id"`
				Content     string `json:"content"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Memory.SaveCoreMemory(c.Request.Context(), body.Scope, body.WorkspaceID, body.Content); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{
				"ok":           true,
				"scope":        body.Scope,
				"workspace_id": body.WorkspaceID,
				"content":      body.Content,
				"tokens":       svc.Memory.EstimateTokens(body.Content),
			})
		})

		mem.GET("/daily", func(c *gin.Context) {
			content, err := svc.Memory.ReadDailyNote(c.Request.Context(), c.Query("scope"), c.Query("workspace_id"), c.Query("date"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"content": content})
		})

		mem.POST("/daily", func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id"`
				Date        string `json:"date"`
				Entry       string `json:"entry"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Memory.AppendDailyNote(c.Request.Context(), body.Scope, body.WorkspaceID, body.Date, body.Entry); err != nil {
				respondServiceError(c, err)
				return
			}
			updated, _ := svc.Memory.ReadDailyNote(c.Request.Context(), body.Scope, body.WorkspaceID, body.Date)
			c.JSON(http.StatusOK, gin.H{"ok": true, "content": updated})
		})

		mem.GET("/candidates", func(c *gin.Context) {
			list, err := svc.Memory.ListCandidates(c.Request.Context(), c.Query("status"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		mem.POST("/candidates/:id/accept", func(c *gin.Context) {
			var body struct {
				EditedContent string `json:"edited_content"`
				Content       string `json:"content"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			edited := body.EditedContent
			if edited == "" {
				edited = body.Content
			}
			if err := svc.Memory.AcceptCandidate(c.Request.Context(), c.Param("id"), edited); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		mem.POST("/candidates/:id/reject", func(c *gin.Context) {
			if err := svc.Memory.RejectCandidate(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		mem.POST("/archive", func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id"`
			}
			if err := bindJSON(c, &body, true); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			archived, err := svc.Memory.ArchiveExpired(c.Request.Context(), body.Scope, body.WorkspaceID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if archived == nil {
				archived = []string{}
			}
			c.JSON(http.StatusOK, gin.H{"archived": archived})
		})

		mem.POST("/estimate-tokens", func(c *gin.Context) {
			var body struct {
				Text string `json:"text"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			c.JSON(http.StatusOK, gin.H{"tokens": svc.Memory.EstimateTokens(body.Text)})
		})

		mem.GET("/search", func(c *gin.Context) {
			sq := sdk.SearchQuery{
				Query:       strings.TrimSpace(c.Query("q")),
				WorkspaceID: strings.TrimSpace(c.Query("workspace_id")),
				TopK:        parseIntQuery(c.Query("top_k")),
			}
			if scope := strings.TrimSpace(c.Query("scope")); scope != "" {
				sq.Scopes = []string{scope}
			}
			hits, err := svc.Memory.Search(c.Request.Context(), sq)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if hits == nil {
				hits = []sdk.SearchHit{}
			}
			c.JSON(http.StatusOK, hits)
		})

		mem.POST("/search", func(c *gin.Context) {
			var q sdk.SearchQuery
			if err := bindJSON(c, &q, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			hits, err := svc.Memory.Search(c.Request.Context(), q)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			if hits == nil {
				hits = []sdk.SearchHit{}
			}
			c.JSON(http.StatusOK, hits)
		})
	}

	retrieval := v1.Group("/retrieval")
	{
		retrieval.GET("/stats", func(c *gin.Context) {
			stats, err := svc.Retrieval.Stats(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, stats)
		})

		retrieval.POST("/reindex", func(c *gin.Context) {
			res, err := svc.Retrieval.Reindex(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})
	}
}
