package kernel

import (
	"encoding/base64"
	"encoding/json"
	"io"
	"net/http"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/mcp"
	"github.com/owl-agent/owl/core/skill"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerExtensionRoutes(v1 *gin.RouterGroup, svc *Services) {
	// ---- Skills (Scoped Global + Workspace pure SKILL.md) ----
	skills := v1.Group("/skills")
	{
		skills.GET("", func(c *gin.Context) {
			list, err := svc.Skills.List(c.Request.Context(), c.Query("scope"), c.Query("workspace_id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		skills.POST("", func(c *gin.Context) {
			var in skill.SaveSkillInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			rec, err := svc.Skills.Save(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, rec)
		})

		skills.POST("/import-zip", func(c *gin.Context) {
			const maxImportBodyBytes = 36 * 1024 * 1024
			rawBody, err := io.ReadAll(io.LimitReader(c.Request.Body, maxImportBodyBytes+1))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "read body failed: " + err.Error()})
				return
			}
			if len(rawBody) > maxImportBodyBytes {
				c.JSON(http.StatusRequestEntityTooLarge, gin.H{"error": "skill archive upload exceeds size limit"})
				return
			}
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id,omitempty"`
				Filename    string `json:"filename,omitempty"`
				DataBase64  string `json:"data_base64"`
			}
			if err := json.Unmarshal(rawBody, &body); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid JSON payload: " + err.Error()})
				return
			}
			decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(body.DataBase64))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": "invalid data_base64: " + err.Error()})
				return
			}
			res, err := svc.Skills.ImportZip(c.Request.Context(), skill.ImportZipInput{
				Scope:       body.Scope,
				WorkspaceID: body.WorkspaceID,
				Filename:    body.Filename,
				Data:        decoded,
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, res)
		})

		skills.POST("/import-github", func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id,omitempty"`
				URL         string `json:"url"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Skills.ImportGitHub(c.Request.Context(), skill.ImportGitHubInput{
				Scope:       body.Scope,
				WorkspaceID: body.WorkspaceID,
				URL:         body.URL,
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, res)
		})

		skills.GET("/:key", func(c *gin.Context) {
			rec, err := svc.Skills.Get(c.Request.Context(), c.Param("key"), c.Query("scope"), c.Query("workspace_id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		skills.PUT("/:key", func(c *gin.Context) {
			var in skill.SaveSkillInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if strings.TrimSpace(in.Key) == "" {
				in.Key = c.Param("key")
			}
			rec, err := svc.Skills.Save(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, rec)
		})

		toggleSkill := func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id"`
				Enabled     bool   `json:"enabled"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Skills.SetEnabled(c.Request.Context(), c.Param("key"), body.Scope, body.WorkspaceID, body.Enabled); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		skills.PATCH("/:key/enabled", toggleSkill)
		skills.PUT("/:key/enabled", toggleSkill)

		skills.DELETE("/:key", func(c *gin.Context) {
			if err := svc.Skills.Delete(c.Request.Context(), c.Param("key"), c.Query("scope"), c.Query("workspace_id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})
	}

	// ---- MCP Client (Scoped Global + Workspace) ----
	mcpGroup := v1.Group("/mcp")
	{
		mcpGroup.GET("/env", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.MCP.ProbeEnvironment(c.Request.Context()))
		})

		mcpGroup.POST("/test", func(c *gin.Context) {
			var cfg mcp.ServerConfig
			if err := bindJSON(c, &cfg, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			view, err := svc.MCP.TestServer(c.Request.Context(), cfg)
			if err != nil {
				if view != nil {
					c.JSON(http.StatusOK, view)
					return
				}
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, view)
		})

		mcpGroup.POST("/import", func(c *gin.Context) {
			var in mcp.ImportInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.MCP.ImportServers(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, res)
		})

		servers := mcpGroup.Group("/servers")
		{
			servers.GET("", func(c *gin.Context) {
				list, err := svc.MCP.ListServers(c.Request.Context(), c.Query("scope"), c.Query("workspace_id"))
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, list)
			})

			servers.POST("", func(c *gin.Context) {
				var cfg mcp.ServerConfig
				if err := bindJSON(c, &cfg, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				view, err := svc.MCP.CreateServer(c.Request.Context(), cfg)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusCreated, view)
			})

			servers.PUT("/:id", func(c *gin.Context) {
				var cfg mcp.ServerConfig
				if err := bindJSON(c, &cfg, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				cfg.ID = c.Param("id")
				view, err := svc.MCP.UpdateServer(c.Request.Context(), cfg)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, view)
			})

			servers.DELETE("/:id", func(c *gin.Context) {
				if err := svc.MCP.DeleteServer(c.Request.Context(), c.Param("id")); err != nil {
					respondServiceError(c, err)
					return
				}
				c.Status(http.StatusNoContent)
			})

			toggleMCP := func(c *gin.Context) {
				var body struct {
					Enabled bool `json:"enabled"`
				}
				if err := bindJSON(c, &body, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				view, err := svc.MCP.SetEnabled(c.Request.Context(), c.Param("id"), body.Enabled)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, view)
			}
			servers.PATCH("/:id/enabled", toggleMCP)
			servers.PUT("/:id/enabled", toggleMCP)

			servers.POST("/:id/connect", func(c *gin.Context) {
				view, err := svc.MCP.Connect(c.Request.Context(), c.Param("id"))
				if err != nil {
					if view != nil {
						c.JSON(http.StatusOK, view)
						return
					}
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, view)
			})

			servers.POST("/:id/disconnect", func(c *gin.Context) {
				if err := svc.MCP.Disconnect(c.Param("id")); err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"ok": true})
			})
		}
	}

	// ---- Tools (Unified Catalog & Scoped Toggles) ----
	toolsGroup := v1.Group("/tools")
	{
		toolsGroup.GET("", func(c *gin.Context) {
			c.JSON(http.StatusOK, svc.Tools.List(c.Query("scope"), c.Query("workspace_id")))
		})

		toggleTool := func(c *gin.Context) {
			var body struct {
				Scope       string `json:"scope"`
				WorkspaceID string `json:"workspace_id"`
				Enabled     bool   `json:"enabled"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Tools.SetEnabled(c.Request.Context(), c.Param("name"), body.Scope, body.WorkspaceID, body.Enabled); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		toolsGroup.PATCH("/:name/enabled", toggleTool)
		toolsGroup.PUT("/:name/enabled", toggleTool)
	}

	// ---- Marketplace (Pluggable Sources + Scoped Install) ----
	market := v1.Group("/market")
	{
		market.GET("/sources", func(c *gin.Context) {
			list, err := svc.Market.ListSources(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		market.POST("/sources", func(c *gin.Context) {
			var src sdk.MarketSource
			if err := bindJSON(c, &src, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			created, err := svc.Market.AddSource(c.Request.Context(), src)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, created)
		})

		market.DELETE("/sources/:id", func(c *gin.Context) {
			if err := svc.Market.RemoveSource(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.Status(http.StatusNoContent)
		})

		market.GET("/items", func(c *gin.Context) {
			list, err := svc.Market.Search(c.Request.Context(), sdk.MarketQuery{
				Query:    c.Query("q"),
				Kind:     c.Query("kind"),
				SourceID: c.Query("source_id"),
				Tag:      c.Query("tag"),
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		market.GET("/search", func(c *gin.Context) {
			page, _ := strconv.Atoi(strings.TrimSpace(c.Query("page")))
			pageSize, _ := strconv.Atoi(strings.TrimSpace(c.Query("page_size")))
			res, err := svc.Market.SearchPage(c.Request.Context(), sdk.MarketQuery{
				Query:    c.Query("q"),
				Kind:     c.Query("kind"),
				SourceID: c.Query("source_id"),
				Tag:      c.Query("tag"),
				Page:     page,
				PageSize: pageSize,
			})
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		market.POST("/install", func(c *gin.Context) {
			var in MarketInstallInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Market.Install(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, res)
		})
	}
}
