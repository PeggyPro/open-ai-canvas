package handler

import (
	"github.com/gin-gonic/gin"
	"yingce/backend/internal/model"
	"yingce/backend/internal/service"
)

func registerVoiceStudioRoutes(r *gin.RouterGroup, svc *service.Service) {
	group := r.Group("/voice-studio")
	group.GET("/profiles", withUser(svc, func(c *gin.Context, u *model.User) {
		catalog, err := svc.VoiceStudioProfiles(c.Request.Context(), u.ID)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, catalog)
	}))
	group.POST("/import", withUser(svc, func(c *gin.Context, u *model.User) {
		var req service.VoiceStudioImportRequest
		if err := decodeStrictJSON(c, &req, 4<<10); err != nil {
			failBind(c, err)
			return
		}
		profile, err := svc.ImportVoiceStudio(c.Request.Context(), u.ID, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, profile)
	}))
	group.POST("/publish", withUser(svc, func(c *gin.Context, u *model.User) {
		var req service.VoiceStudioPublishRequest
		if err := decodeStrictJSON(c, &req, 16<<10); err != nil {
			failBind(c, err)
			return
		}
		profile, err := svc.PublishVoiceStudio(c.Request.Context(), u.ID, req)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, profile)
	}))
	group.POST("/speech", withUser(svc, func(c *gin.Context, u *model.User) {
		var req struct {
			VoiceProfileID string `json:"voiceProfileId"`
			Text           string `json:"text"`
			Instruct       string `json:"instruct"`
		}
		if err := decodeStrictJSON(c, &req, 8<<10); err != nil {
			failBind(c, err)
			return
		}
		resource, err := svc.SynthesizeVoiceStudio(c.Request.Context(), u.ID, req.VoiceProfileID, req.Text, req.Instruct)
		if err != nil {
			failService(c, err)
			return
		}
		ok(c, gin.H{"resourceId": resource.ID, "durationMs": resource.DurationMs})
	}))
}
