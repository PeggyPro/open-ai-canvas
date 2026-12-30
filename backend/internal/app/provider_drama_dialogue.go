package app

import (
	"encoding/base64"
	"errors"
	"strings"

	"yingce/backend/internal/model"
	"yingce/backend/internal/protocol"
)

const dramaDialogueTrackKey = "dramaDialogueTrackResourceId"
const dialogueProtocol = "lxmone-h3-workflow"

func supportsDialogue(profile dramaVideoProfile) bool {
	return profile.video != nil && profile.video.providerID == dialogueProtocol && profile.video.providerModel == "h3-action"
}

func isLocalH3Adapter(base string) bool {
	switch strings.TrimRight(base, "/") {
	case "http://127.0.0.1:5683", "http://localhost:5683", "http://[::1]:5683":
		return true
	}
	return false
}

func (p dramaSegmentPreparation) validateDialogueTrack(profile dramaVideoProfile, draft dramaSegmentDraft, segment model.DramaSegment, request *DramaSegmentRequest) error {
	if !supportsDialogue(profile) {
		return errors.New("本段已采用外部音轨，请使用本机 h3-action 或先恢复模型原声")
	}
	if request.Seconds < 1 || request.Seconds > 5 || draft.view.DurationMs > 5000 {
		return errors.New("本机外部音轨一次只支持 1–5 秒，请先拆段")
	}
	state, err := parseSegmentDialogue(segment.DialogueJSON)
	if err != nil {
		return err
	}
	if state.Script != dialogueScriptKey(draft.shots) {
		return errors.New("台词、说话人或镜头时长已变化，请重新确认本段音轨")
	}
	resource, err := p.resource(state.TrackResourceID)
	if err != nil || resource == nil || resource.Kind != "audio" || resource.Status != model.ResourceStatusReady {
		return errors.New("本段采用的音轨不可用，请重新应用配音")
	}
	return nil
}

// 只持久化资源 ID。实际发向本机适配器前校验作品归属、当前采用的轨道和最终路由。
func (s *Service) prepareDialogueTrack(userID string, input *canvasGenerationInput) error {
	if _, ok := input.Metadata[dramaDialogueTrackKey]; !ok {
		return nil
	}
	id := metadataString(input.Metadata, dramaDialogueTrackKey)
	cfg := input.Config
	if id == "" || input.Mode != "video" || cfg.ChannelID == "" || cfg.Model != "h3-action" ||
		cfg.InterfaceType != dialogueProtocol || !isLocalH3Adapter(cfg.BaseURL) || len(input.ReferenceAudios) != 0 ||
		metadataString(input.Metadata, "source") != "drama_production" {
		return errors.New("成品对白只可随本机 h3-action 短剧任务发送，不能与参考音频混用")
	}
	projectID := metadataString(input.Metadata, "domainProjectId")
	if _, err := s.repo.ProjectForUser(userID, projectID); err != nil {
		return dramaLookupError(err)
	}
	channel, err := s.repo.SystemChannel(cfg.ChannelID)
	if err != nil || channel.ProxyURL != "" || !isLocalH3Adapter(channel.BaseURL) {
		return errors.New("成品对白必须使用本机 H3 直连渠道")
	}
	seg, err := s.repo.DramaSegment(projectID, metadataString(input.Metadata, "shotId"))
	if err != nil {
		return dramaLookupError(err)
	}
	state, err := parseSegmentDialogue(seg.DialogueJSON)
	if err != nil || state.Mode == "native" || state.TrackResourceID != id || seg.EpisodeID != metadataString(input.Metadata, "episodeId") {
		return errors.New("本段采用的音轨已更换，请刷新后重新提交")
	}
	wav, err := s.readDialogueWAV(userID, id)
	if err != nil {
		return err
	}
	pcm, err := decodeDialogueWAV(wav)
	if err != nil || pcm.durationMs() > 4458 {
		return errors.New("成品音轨格式或时长不符合本机 H3 要求")
	}
	input.dialogueWAV = "data:audio/wav;base64," + base64.StdEncoding.EncodeToString(wav)
	return nil
}

// 专用成品轨独立于参考音频配额，首段与尾帧续拍共用同一份本地协议。
func attachDialogueTrack(input canvasGenerationInput, spec *protocol.RequestSpec) error {
	if _, ok := input.Metadata[dramaDialogueTrackKey]; !ok {
		return nil
	}
	body, ok := spec.Body.(map[string]any)
	if !ok || input.dialogueWAV == "" || body["model"] != "h3-action" ||
		input.Config.InterfaceType != dialogueProtocol || !isLocalH3Adapter(input.Config.BaseURL) ||
		(body["audio"] != nil && body["audio"] != "") || (spec.Path != "/v1/videos/generations" && spec.Path != "/videos/generations") {
		return errors.New("本机 H3 协议与已采用音轨不匹配，未提交视频")
	}
	body["audio"] = input.dialogueWAV
	body["audio_mode"] = "lock_source"
	return nil
}
