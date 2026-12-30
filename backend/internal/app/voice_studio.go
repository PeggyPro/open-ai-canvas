package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"yingce/backend/internal/model"
)

type VoiceStudioImportRequest struct {
	ChannelID string `json:"channelId"`
	RemoteID  string `json:"remoteId"`
	Name      string `json:"name"`
}

type VoiceStudioPublishRequest struct {
	ChannelID        string `json:"channelId"`
	SampleResourceID string `json:"sampleResourceId"`
	Name             string `json:"name"`
	RefText          string `json:"refText"`
	Confirmed        bool   `json:"confirmed"`
}

type VoiceStudioRemoteProfile struct {
	ID             string `json:"id"`
	Name           string `json:"name"`
	Kind           string `json:"kind"`
	Language       string `json:"language"`
	VoiceProfileID string `json:"voiceProfileId,omitempty"`
}

type VoiceStudioBinding struct {
	VoiceProfileID string `json:"voiceProfileId"`
	RemoteID       string `json:"remoteId"`
	Status         string `json:"status"`
}

type VoiceStudioCatalog struct {
	ChannelID   string                     `json:"channelId"`
	ChannelName string                     `json:"channelName"`
	Model       string                     `json:"model"`
	Profiles    []VoiceStudioRemoteProfile `json:"profiles"`
	Bindings    []VoiceStudioBinding       `json:"bindings"`
}

// 一个已发布版本对应用户声音库的一行，旧版本留给已有角色和已录制的台词。
func voiceStudioIdentity(key string) (channelID, remoteID string) {
	parts := strings.Split(key, ":")
	if len(parts) != 4 || parts[0] != "vs1" || !voiceStudioID.MatchString(parts[1]) || !voiceStudioID.MatchString(parts[2]) || len(parts[3]) != 64 {
		return "", ""
	}
	return parts[1], parts[2]
}

func (s *Service) VoiceStudioProfiles(ctx context.Context, userID string) (*VoiceStudioCatalog, error) {
	client, err := s.voiceStudioFor(userID, "")
	if err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 50*time.Second)
	defer cancel()
	remote, err := client.profiles(ctx)
	if err != nil {
		return nil, err
	}
	local, err := s.repo.VoiceProfiles(userID)
	if err != nil {
		return nil, err
	}
	result := &VoiceStudioCatalog{ChannelID: client.channelID, ChannelName: client.name, Model: voiceStudioEngine, Profiles: []VoiceStudioRemoteProfile{}, Bindings: []VoiceStudioBinding{}}
	index := map[string]int{}
	for _, p := range remote {
		if !voiceStudioID.MatchString(p.ID) {
			continue
		}
		if _, duplicate := index[p.ID]; duplicate {
			return nil, NewAppError(http.StatusBadGateway, "VoiceStudio 返回了重复的音色编号，无法确认绑定")
		}
		index[p.ID] = len(result.Profiles)
		result.Profiles = append(result.Profiles, VoiceStudioRemoteProfile{ID: p.ID, Name: p.Name, Kind: p.Kind, Language: p.Language})
	}
	// 仅校验实际导入过的声音，同一音色多个旧版本共用一次远端读取。
	current := map[string]string{}
	for _, p := range local {
		if p.Provider != voiceStudioProvider {
			continue
		}
		channelID, remoteID := voiceStudioIdentity(p.VoiceKey)
		binding := VoiceStudioBinding{VoiceProfileID: p.ID, RemoteID: remoteID, Status: "unavailable"}
		i, exists := index[remoteID]
		switch {
		case channelID != client.channelID:
			binding.Status = "unavailable"
		case !exists:
			binding.Status = "missing"
		case result.Profiles[i].Kind != "clone":
			binding.Status = "changed"
		default:
			if _, ok := current[remoteID]; !ok {
				current[remoteID] = ""
				if snapshot, err := client.snapshot(ctx, remoteID); err == nil {
					current[remoteID] = snapshot.key
				}
			}
			if current[remoteID] == p.VoiceKey {
				binding.Status = "ready"
				result.Profiles[i].VoiceProfileID = p.ID
			} else if current[remoteID] != "" {
				binding.Status = "changed"
			}
		}
		result.Bindings = append(result.Bindings, binding)
	}
	return result, nil
}

func (s *Service) ImportVoiceStudio(ctx context.Context, userID string, input VoiceStudioImportRequest) (VoiceProfileSummary, error) {
	if input.ChannelID == "" || utf8.RuneCountInString(input.Name) > 80 {
		return VoiceProfileSummary{}, BadAuthRequest("请选择渠道，声音名称最多 80 字")
	}
	client, err := s.voiceStudioFor(userID, input.ChannelID)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	snapshot, err := client.snapshot(ctx, input.RemoteID)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	return s.saveStudioProfile(userID, firstNonEmpty(strings.TrimSpace(input.Name), snapshot.profile.Name), snapshot)
}

func (s *Service) saveStudioProfile(userID, name string, snapshot *studioSnapshot) (VoiceProfileSummary, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 80 {
		return VoiceProfileSummary{}, BadAuthRequest("声音名称应为 1 至 80 字")
	}
	// 使用现有资源上传幂等键及声音库唯一索引，重试导入不会生成新的音色版本。
	resource, err := s.UploadGeneratedResourceFile(userID, "voice-reference.wav", int64(len(snapshot.wav)), "audio", 0, 0, snapshot.durationMs, bytes.NewReader(snapshot.wav), snapshot.key)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	now := time.Now()
	profile := model.VoiceProfile{
		ID: newID(), UserID: userID, Name: name, Provider: voiceStudioProvider, VoiceKey: snapshot.key,
		Language: truncateRunes(snapshot.profile.Language, 80), Timbre: "VoiceStudio 固定音色", SampleResourceID: resource.ID,
		CompatibleModelsJSON: `["` + voiceStudioEngine + `"]`, Status: "active", CreatedAt: now, UpdatedAt: now,
	}
	if err = s.repo.EnsureVoiceProfiles([]model.VoiceProfile{profile}); err != nil {
		return VoiceProfileSummary{}, err
	}
	profiles, err := s.repo.VoiceProfiles(userID)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	for _, row := range profiles {
		if row.Provider == voiceStudioProvider && row.VoiceKey == snapshot.key {
			return voiceProfileSummary(row), nil
		}
	}
	return VoiceProfileSummary{}, BadAuthRequest("此声音版本已停用，请重新确认")
}

// 供应商创建接口没有幂等键。本机串行执行查重和创建，超时后以名称、逐字稿和音频共同对账。
var studioPublishLock sync.Mutex

func (s *Service) PublishVoiceStudio(ctx context.Context, userID string, input VoiceStudioPublishRequest) (VoiceProfileSummary, error) {
	name, refText := strings.TrimSpace(input.Name), strings.TrimSpace(input.RefText)
	if !input.Confirmed || input.ChannelID == "" || input.SampleResourceID == "" {
		return VoiceProfileSummary{}, BadAuthRequest("请选择本人的样音，并确认有权使用该录音和创建声音档案")
	}
	if name == "" || utf8.RuneCountInString(name) > 80 || refText == "" || utf8.RuneCountInString(refText) > 1000 {
		return VoiceProfileSummary{}, BadAuthRequest("名称应为 1 至 80 字，录音逐字稿应为 1 至 1000 字")
	}
	client, err := s.voiceStudioFor(userID, input.ChannelID)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	resource, stream, err := s.OpenResource(userID, input.SampleResourceID)
	if err != nil {
		return VoiceProfileSummary{}, BadAuthRequest("无法读取当前账号的样音资源")
	}
	defer stream.Close()
	if resource.Kind != "audio" || resource.Size > voiceStudioMaxWAV {
		return VoiceProfileSummary{}, BadAuthRequest("请选择不超过 24 MiB 的 WAV 音频")
	}
	wav, err := io.ReadAll(io.LimitReader(stream, voiceStudioMaxWAV+1))
	if err != nil || int64(len(wav)) != resource.Size || len(wav) > voiceStudioMaxWAV {
		return VoiceProfileSummary{}, BadAuthRequest("样音文件过大或不完整")
	}
	if _, err = studioWAVDuration(wav); err != nil {
		return VoiceProfileSummary{}, err
	}
	if !studioPublishLock.TryLock() {
		return VoiceProfileSummary{}, NewAppError(http.StatusConflict, "正在发布其他音色，请稍后重试")
	}
	defer studioPublishLock.Unlock()
	profiles, err := client.profiles(ctx)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	remoteID := ""
	for _, p := range profiles {
		if strings.TrimSpace(p.Name) != name {
			continue
		}
		if remoteID != "" || p.Kind != "clone" || p.RefText != refText || !voiceStudioID.MatchString(p.ID) {
			return VoiceProfileSummary{}, NewAppError(http.StatusConflict, "VoiceStudio 已有同名档案，请从已有音色导入或更换版本名")
		}
		remoteID = p.ID
	}
	if remoteID == "" {
		remoteID, err = client.createClone(ctx, name, refText, wav)
		if err != nil {
			return VoiceProfileSummary{}, err
		}
	}
	snapshot, err := client.snapshot(ctx, remoteID)
	if err != nil {
		return VoiceProfileSummary{}, err
	}
	if snapshot.profile.RefText != refText || !bytes.Equal(snapshot.wav, wav) {
		return VoiceProfileSummary{}, NewAppError(http.StatusConflict, "远端档案与提交的录音或逐字稿不符，请刷新后重新确认")
	}
	return s.saveStudioProfile(userID, name, snapshot)
}

func (s *Service) SynthesizeVoiceStudio(ctx context.Context, userID, voiceProfileID, text, instruct string) (*model.Resource, error) {
	text, instruct = strings.TrimSpace(text), strings.TrimSpace(instruct)
	if text == "" || utf8.RuneCountInString(text) > 300 || utf8.RuneCountInString(instruct) > 240 {
		return nil, BadAuthRequest("每次录制 1 至 300 字，演绎指导最多 240 字")
	}
	profile, err := s.repo.VoiceProfileForUser(userID, voiceProfileID)
	if err != nil || profile.Status != "active" || profile.Provider != voiceStudioProvider {
		return nil, BadAuthRequest("请绑定当前账号的 VoiceStudio 固定音色")
	}
	channelID, remoteID := voiceStudioIdentity(profile.VoiceKey)
	if channelID == "" {
		return nil, BadAuthRequest("音色版本信息不完整，请重新导入")
	}
	client, err := s.voiceStudioFor(userID, channelID)
	if err != nil {
		return nil, err
	}
	check := func() error {
		current, err := client.snapshot(ctx, remoteID)
		if err != nil {
			return err
		}
		if current.key != profile.VoiceKey {
			return NewAppError(http.StatusConflict, "VoiceStudio 的录音或配置已变化，请试听并绑定新版本")
		}
		return nil
	}
	if err = check(); err != nil {
		return nil, err
	}
	payload := map[string]any{"model": voiceStudioEngine, "voice": remoteID, "input": text, "language": "zh", "response_format": "wav"}
	if instruct != "" {
		payload["description"] = instruct
	}
	body, err := json.Marshal(payload)
	if err != nil {
		return nil, err
	}
	data, err := client.request(ctx, "/v1/audio/speech", "application/json", body, voiceStudioMaxWAV)
	if err != nil {
		return nil, err
	}
	duration, err := studioWAVDuration(data)
	if err != nil {
		return nil, err
	}
	// 供应商推理可能排队数分钟，期间音色若被替换，不保存可能串音的结果。
	if err = check(); err != nil {
		return nil, err
	}
	return s.UploadGeneratedResourceFile(userID, "dialogue.wav", int64(len(data)), "audio", 0, 0, duration, bytes.NewReader(data))
}
