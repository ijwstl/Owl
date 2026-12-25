package kernel

import (
	"encoding/json"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/vcs"
	"github.com/owl-agent/owl/core/workspace"
	"github.com/owl-agent/owl/pkg/sdk"
)

func registerWorkspaceRoutes(v1 *gin.RouterGroup, svc *Services) {
	ws := v1.Group("/workspaces")
	{
		ws.GET("", func(c *gin.Context) {
			list, err := svc.Workspaces.List(c.Request.Context())
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		reorderWS := func(c *gin.Context) {
			var body struct {
				WorkspaceIDs []string `json:"workspace_ids"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			list, err := svc.Workspaces.Reorder(c.Request.Context(), body.WorkspaceIDs)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		}
		ws.PATCH("/reorder", reorderWS)
		ws.PUT("/reorder", reorderWS)

		ws.POST("", func(c *gin.Context) {
			var body struct {
				Name              string                `json:"name"`
				Description       string                `json:"description"`
				Paths             json.RawMessage       `json:"paths"`
				MemoryEnabled     *bool                 `json:"memory_enabled,omitempty"`
				MemoryStorageMode sdk.MemoryStorageMode `json:"memory_storage_mode,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			type pathInput struct {
				Path     string `json:"path"`
				Readonly bool   `json:"readonly"`
			}
			var strPaths []string
			var objPaths []pathInput
			if len(body.Paths) > 0 && string(body.Paths) != "null" {
				var tryStrings []string
				if err := json.Unmarshal(body.Paths, &tryStrings); err == nil {
					for _, p := range tryStrings {
						if trimmed := strings.TrimSpace(p); trimmed != "" {
							strPaths = append(strPaths, trimmed)
						}
					}
				} else if err2 := json.Unmarshal(body.Paths, &objPaths); err2 == nil {
					for _, p := range objPaths {
						if trimmed := strings.TrimSpace(p.Path); trimmed != "" {
							strPaths = append(strPaths, trimmed)
						}
					}
				} else {
					c.JSON(http.StatusBadRequest, gin.H{"error": "invalid paths field"})
					return
				}
			}

			created, err := svc.Workspaces.Create(c.Request.Context(), body.Name, body.Description, strPaths)
			if err != nil {
				respondServiceError(c, err)
				return
			}

			if len(objPaths) > 0 {
				readonlyByCanon := make(map[string]bool, len(objPaths))
				for _, op := range objPaths {
					if op.Readonly {
						if canon, cerr := workspace.CanonicalizePath(op.Path); cerr == nil {
							readonlyByCanon[canon] = true
						}
					}
				}
				for _, wp := range created.Paths {
					if readonlyByCanon[wp.Path] {
						_ = svc.Workspaces.SetPathReadonly(c.Request.Context(), created.ID, wp.ID, true)
					}
				}
			}

			if body.MemoryEnabled != nil || body.MemoryStorageMode != "" {
				enabled := created.MemoryEnabled
				if body.MemoryEnabled != nil {
					enabled = *body.MemoryEnabled
				}
				mode := created.MemoryStorageMode
				if body.MemoryStorageMode != "" {
					mode = body.MemoryStorageMode
				}
				if updated, err := svc.Workspaces.SetMemoryConfig(c.Request.Context(), created.ID, enabled, mode); err == nil {
					created = updated
				}
			}
			if refreshed, err := svc.Workspaces.Get(c.Request.Context(), created.ID); err == nil {
				created = refreshed
			}
			c.JSON(http.StatusCreated, created)
		})

		ws.GET("/file-preview", func(c *gin.Context) {
			rawPath := c.Query("path")
			sessionID := c.Query("session_id")
			workspaceID := c.Query("workspace_id")
			res, err := svc.Workspaces.PreviewFile(c.Request.Context(), rawPath, sessionID, workspaceID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.GET("/file-raw", func(c *gin.Context) {
			absPath, mimeType, err := svc.Workspaces.ResolvePreviewFile(
				c.Request.Context(),
				c.Query("path"),
				c.Query("session_id"),
				c.Query("workspace_id"),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			f, err := os.Open(absPath)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			defer func() { _ = f.Close() }()

			info, err := f.Stat()
			if err != nil {
				respondServiceError(c, err)
				return
			}

			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cache-Control", "private, max-age=60")
			if mimeType != "" {
				c.Header("Content-Type", mimeType)
			}
			http.ServeContent(c.Writer, c.Request, filepath.Base(absPath), info.ModTime(), f)
		})

		ws.POST("/reveal-file", func(c *gin.Context) {
			var body struct {
				Path        string `json:"path"`
				SessionID   string `json:"session_id"`
				WorkspaceID string `json:"workspace_id"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			resolved, err := svc.Workspaces.RevealFile(c.Request.Context(), body.Path, body.SessionID, body.WorkspaceID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "path": resolved})
		})

		ws.GET("/:id", func(c *gin.Context) {
			item, err := svc.Workspaces.Get(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, item)
		})

		ws.GET("/:id/files", func(c *gin.Context) {
			limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
			list, err := svc.Workspaces.SearchFiles(c.Request.Context(), c.Param("id"), c.Query("q"), limit)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		ws.GET("/:id/tree", func(c *gin.Context) {
			list, err := svc.Workspaces.ListDirectory(c.Request.Context(), c.Param("id"), c.Query("dir"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		// Read-only Version Control (Git & SVN) inspection routes
		ws.GET("/:id/vcs/repos", func(c *gin.Context) {
			repos, err := svc.Workspaces.ListVCSRepos(c.Request.Context(), c.Param("id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, repos)
		})

		ws.GET("/:id/vcs/status", func(c *gin.Context) {
			res, err := svc.Workspaces.GetVCSStatus(c.Request.Context(), c.Param("id"), c.Query("path_id"))
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.GET("/:id/vcs/diff", func(c *gin.Context) {
			res, err := svc.Workspaces.GetVCSWorkingDiff(
				c.Request.Context(),
				c.Param("id"),
				c.Query("path_id"),
				c.Query("file"),
				c.Query("section"),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.GET("/:id/vcs/history", func(c *gin.Context) {
			limit, _ := strconv.Atoi(strings.TrimSpace(c.Query("limit")))
			skip, _ := strconv.Atoi(strings.TrimSpace(c.Query("skip")))
			allRaw := strings.ToLower(strings.TrimSpace(c.Query("all")))
			allBranches := allRaw != "0" && allRaw != "false"
			res, err := svc.Workspaces.GetVCSHistory(
				c.Request.Context(),
				c.Param("id"),
				c.Query("path_id"),
				vcs.HistoryOptions{
					Limit:       limit,
					Skip:        skip,
					AllBranches: allBranches,
					BeforeRev:   c.Query("before_rev"),
				},
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.GET("/:id/vcs/commit", func(c *gin.Context) {
			res, err := svc.Workspaces.GetVCSCommitDetail(
				c.Request.Context(),
				c.Param("id"),
				c.Query("path_id"),
				c.Query("hash"),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.GET("/:id/vcs/commit-diff", func(c *gin.Context) {
			res, err := svc.Workspaces.GetVCSCommitDiff(
				c.Request.Context(),
				c.Param("id"),
				c.Query("path_id"),
				c.Query("hash"),
				c.Query("file"),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.POST("/:id/vcs/stage", func(c *gin.Context) {
			var body struct {
				PathID string   `json:"path_id"`
				Files  []string `json:"files"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Workspaces.StageVCSFiles(c.Request.Context(), c.Param("id"), body.PathID, body.Files); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		ws.POST("/:id/vcs/unstage", func(c *gin.Context) {
			var body struct {
				PathID string   `json:"path_id"`
				Files  []string `json:"files"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Workspaces.UnstageVCSFiles(c.Request.Context(), c.Param("id"), body.PathID, body.Files); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		ws.POST("/:id/vcs/commit", func(c *gin.Context) {
			var body struct {
				PathID  string `json:"path_id"`
				Message string `json:"message"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Workspaces.CommitVCS(c.Request.Context(), c.Param("id"), body.PathID, body.Message)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.POST("/:id/vcs/pull", func(c *gin.Context) {
			var body struct {
				PathID string `json:"path_id"`
			}
			_ = bindJSON(c, &body, true)
			res, err := svc.Workspaces.PullVCS(c.Request.Context(), c.Param("id"), body.PathID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.POST("/:id/vcs/fetch", func(c *gin.Context) {
			var body struct {
				PathID string `json:"path_id"`
			}
			_ = bindJSON(c, &body, true)
			res, err := svc.Workspaces.FetchVCS(c.Request.Context(), c.Param("id"), body.PathID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.POST("/:id/vcs/push", func(c *gin.Context) {
			var body struct {
				PathID string `json:"path_id"`
			}
			_ = bindJSON(c, &body, true)
			res, err := svc.Workspaces.PushVCS(c.Request.Context(), c.Param("id"), body.PathID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		ws.POST("/:id/vcs/discard", func(c *gin.Context) {
			var body struct {
				PathID  string   `json:"path_id"`
				Files   []string `json:"files"`
				Section string   `json:"section"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Workspaces.DiscardVCSFiles(c.Request.Context(), c.Param("id"), body.PathID, body.Files, body.Section); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		ws.POST("/:id/vcs/delete", func(c *gin.Context) {
			var body struct {
				PathID  string   `json:"path_id"`
				Files   []string `json:"files"`
				Section string   `json:"section"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			if err := svc.Workspaces.DeleteVCSFiles(c.Request.Context(), c.Param("id"), body.PathID, body.Files, body.Section); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		updateWS := func(c *gin.Context) {
			var body struct {
				Name        string `json:"name"`
				Description string `json:"description"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			updated, err := svc.Workspaces.Update(c.Request.Context(), c.Param("id"), body.Name, body.Description)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		}
		ws.PUT("/:id", updateWS)
		ws.PATCH("/:id", updateWS)

		ws.DELETE("/:id", func(c *gin.Context) {
			if err := svc.Workspaces.Delete(c.Request.Context(), c.Param("id")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		ws.POST("/:id/open-folder", func(c *gin.Context) {
			var body struct {
				PathID string `json:"path_id,omitempty"`
			}
			_ = bindJSON(c, &body, true)
			openedPath, err := svc.Workspaces.OpenFolderPath(c.Request.Context(), c.Param("id"), body.PathID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true, "path": openedPath})
		})

		updateMemoryCfg := func(c *gin.Context) {
			var body struct {
				MemoryEnabled     *bool                  `json:"memory_enabled,omitempty"`
				MemoryStorageMode *sdk.MemoryStorageMode `json:"memory_storage_mode,omitempty"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			wsID := c.Param("id")
			existing, err := svc.Workspaces.Get(c.Request.Context(), wsID)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			enabled := existing.MemoryEnabled
			if body.MemoryEnabled != nil {
				enabled = *body.MemoryEnabled
			}
			mode := existing.MemoryStorageMode
			if body.MemoryStorageMode != nil && *body.MemoryStorageMode != "" {
				mode = *body.MemoryStorageMode
			}
			if mode == "" {
				mode = sdk.MemoryStorageAppData
			}
			updated, err := svc.Workspaces.SetMemoryConfig(c.Request.Context(), wsID, enabled, mode)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, updated)
		}
		ws.PUT("/:id/memory", updateMemoryCfg)
		ws.PATCH("/:id/memory", updateMemoryCfg)

		ws.POST("/:id/paths", func(c *gin.Context) {
			var body struct {
				Path     string `json:"path"`
				Readonly bool   `json:"readonly"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			wp, err := svc.Workspaces.AddPath(c.Request.Context(), c.Param("id"), body.Path, body.Readonly)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, wp)
		})

		ws.DELETE("/:id/paths/:pathID", func(c *gin.Context) {
			if err := svc.Workspaces.RemovePath(c.Request.Context(), c.Param("id"), c.Param("pathID")); err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		})

		setReadonly := func(c *gin.Context) {
			var body struct {
				Readonly bool `json:"readonly"`
			}
			if err := bindJSON(c, &body, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			wsID := c.Param("id")
			pathID := c.Param("pathID")
			if err := svc.Workspaces.SetPathReadonly(c.Request.Context(), wsID, pathID, body.Readonly); err != nil {
				respondServiceError(c, err)
				return
			}
			if cur, err := svc.Workspaces.Get(c.Request.Context(), wsID); err == nil {
				for _, wp := range cur.Paths {
					if wp.ID == pathID {
						c.JSON(http.StatusOK, wp)
						return
					}
				}
			}
			c.JSON(http.StatusOK, gin.H{"ok": true})
		}
		ws.PATCH("/:id/paths/:pathID", setReadonly)
		ws.PUT("/:id/paths/:pathID", setReadonly)
	}

	// ---- Chat Composer Attachments (Pasted Images & Dropped Files) ----
	att := v1.Group("/attachments")
	{
		att.POST("", func(c *gin.Context) {
			raw, err := io.ReadAll(io.LimitReader(c.Request.Body, 22*1024*1024))
			if err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			var in UploadAttachmentInput
			if err := json.Unmarshal(raw, &in); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Workspaces.UploadAttachment(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusCreated, res)
		})

		att.GET("/file", func(c *gin.Context) {
			absPath, mimeType, err := svc.Workspaces.ResolveAttachmentFile(
				c.Request.Context(),
				c.Query("path"),
				c.Query("session_id"),
				c.Query("workspace_id"),
			)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.Header("X-Content-Type-Options", "nosniff")
			c.Header("Cache-Control", "private, max-age=300")
			if mimeType != "" {
				c.Header("Content-Type", mimeType)
			}
			c.File(absPath)
		})
	}
}
