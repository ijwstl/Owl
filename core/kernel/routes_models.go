package kernel

import (
	"net/http"
	"strings"

	"github.com/gin-gonic/gin"
	"github.com/owl-agent/owl/core/config"
)

func registerModelRoutes(v1 *gin.RouterGroup, svc *Services) {
	models := v1.Group("/models")
	{
		updateRoles := func(c *gin.Context) {
			var roles config.ModelRoles
			if err := bindJSON(c, &roles, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			eff, err := svc.Models.UpdateRoles(c.Request.Context(), roles)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, eff)
		}
		models.PUT("/roles", updateRoles)
		models.PATCH("/roles", updateRoles)

		models.POST("/fetch", func(c *gin.Context) {
			var in FetchModelsInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			list, err := svc.Models.FetchModels(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, list)
		})

		models.POST("/probe", func(c *gin.Context) {
			var in ProbeModelInput
			if err := bindJSON(c, &in, false); err != nil {
				c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
				return
			}
			res, err := svc.Models.ProbeModel(c.Request.Context(), in)
			if err != nil {
				respondServiceError(c, err)
				return
			}
			c.JSON(http.StatusOK, res)
		})

		providers := models.Group("/providers")
		{
			providers.GET("", func(c *gin.Context) {
				c.JSON(http.StatusOK, svc.Models.ListProviders())
			})

			providers.POST("", func(c *gin.Context) {
				var p config.ModelProviderConfig
				if err := bindJSON(c, &p, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				eff, err := svc.Models.SaveProvider(c.Request.Context(), p)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, eff)
			})

			providers.PUT("/:id", func(c *gin.Context) {
				var p config.ModelProviderConfig
				if err := bindJSON(c, &p, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				if strings.TrimSpace(p.ID) == "" {
					p.ID = c.Param("id")
				}
				eff, err := svc.Models.SaveProvider(c.Request.Context(), p)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, eff)
			})

			providers.DELETE("/:id", func(c *gin.Context) {
				eff, err := svc.Models.DeleteProvider(c.Request.Context(), c.Param("id"))
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, eff)
			})

			setAPIKey := func(c *gin.Context) {
				var body struct {
					APIKey string `json:"api_key"`
				}
				if err := bindJSON(c, &body, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				id := c.Param("id")
				masked, err := svc.Models.SetProviderAPIKey(id, body.APIKey)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{
					"provider_id":    id,
					"has_api_key":    true,
					"api_key_masked": masked,
					"api_key_mask":   masked,
				})
			}
			providers.PUT("/:id/api-key", setAPIKey)
			providers.PUT("/:id/apikey", setAPIKey)

			delAPIKey := func(c *gin.Context) {
				if err := svc.Models.DeleteProviderAPIKey(c.Param("id")); err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, gin.H{"ok": true})
			}
			providers.DELETE("/:id/api-key", delAPIKey)
			providers.DELETE("/:id/apikey", delAPIKey)

			providers.GET("/:id/models", func(c *gin.Context) {
				list, err := svc.Models.ListRemoteModels(c.Request.Context(), c.Param("id"))
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, list)
			})

			providers.POST("/:id/models/probe", func(c *gin.Context) {
				var in ProbeModelInput
				if err := bindJSON(c, &in, false); err != nil {
					c.JSON(http.StatusBadRequest, gin.H{"error": err.Error()})
					return
				}
				in.ProviderID = c.Param("id")
				res, err := svc.Models.ProbeModel(c.Request.Context(), in)
				if err != nil {
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, res)
			})

			providers.POST("/:id/test", func(c *gin.Context) {
				res, err := svc.Models.TestProvider(c.Request.Context(), c.Param("id"))
				if err != nil {
					if res != nil {
						c.JSON(http.StatusOK, res)
						return
					}
					respondServiceError(c, err)
					return
				}
				c.JSON(http.StatusOK, res)
			})
		}
	}
}
