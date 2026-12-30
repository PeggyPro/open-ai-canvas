package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime/multipart"
	"net"
	"net/http"
	"regexp"
	"strings"
	"time"

	"gorm.io/gorm"
	"yingce/backend/internal/model"
)

const voiceStudioProvider = "voicestudio"
const voiceStudioEngine = "indextts2"
const voiceStudioMaxWAV = 24 << 20

var voiceStudioID = regexp.MustCompile(`^[a-zA-Z0-9_-]{1,48}$`)

type voiceStudioClient struct {
	channelID string
	name      string
	origin    string
	key       string
	headers   []OutboundHeader
	http      *http.Client
}

// VoiceStudio 服务没有按影策用户隔离档案，只有本机系统渠道的管理员可以读写。
func (s *Service) voiceStudioFor(userID, expectedChannelID string) (*voiceStudioClient, error) {
	user, err := s.repo.User(userID)
	if errors.Is(err, gorm.ErrRecordNotFound) {
		return nil, Unauthorized("账号不存在")
	}
	if err != nil {
		return nil, err
	}
	if err = s.RequireAdmin(user); err != nil {
		return nil, err
	}
	if user.Status != model.UserStatusActive {
		return nil, Forbidden("账号不可用")
	}
	channels, err := s.repo.SystemChannels(false)
	if err != nil {
		return nil, err
	}
	for _, channel := range channels {
		if !strings.EqualFold(strings.TrimSpace(channel.Name), "VoiceStudio") || (expectedChannelID != "" && channel.ID != expectedChannelID) {
			continue
		}
		m, err := s.SystemChannelModel(channel.ID, voiceStudioEngine)
		if errors.Is(err, gorm.ErrRecordNotFound) {
			continue
		}
		if err != nil {
			return nil, err
		}
		if m.Capability != "audio" || m.Protocol != model.ChannelInterfaceOpenAIAudio || firstNonEmpty(m.ProviderModelKey, m.ModelKey) != voiceStudioEngine {
			continue
		}
		url, err := s.ValidateChannelOutboundURL(channel.BaseURL)
		if err != nil {
			return nil, err
		}
		host := url.Hostname()
		if (!net.ParseIP(host).IsLoopback() && !strings.EqualFold(host, "localhost")) || url.RawQuery != "" || url.ForceQuery || url.Fragment != "" || channel.ProxyURL != "" {
			return nil, BadAuthRequest("私有音色只能通过本机 VoiceStudio 渠道直连")
		}
		if err = s.decryptSystemChannelSecrets(&channel); err != nil {
			return nil, err
		}
		headers, err := ParseOutboundHeadersJSON(channel.HeadersJSON)
		if err != nil {
			return nil, err
		}
		// IndexTTS 冷启动包含模型加载，显存紧张时可能接近三分钟。
		client := s.OutboundHTTPClientForChannel(5*time.Minute, url, "")
		client.CheckRedirect = func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }
		return &voiceStudioClient{channelID: channel.ID, name: channel.Name, origin: strings.TrimSuffix(strings.TrimRight(url.String(), "/"), "/v1"), key: channel.APIKey, headers: headers, http: client}, nil
	}
	return nil, BadAuthRequest("请在系统渠道中启用本机 VoiceStudio 及其 " + voiceStudioEngine + " 音频模型")
}

// 所有路径由本服务构造，禁止将上游提供的 audio_url 或浏览器 URL 用作请求目标。
func (c *voiceStudioClient) request(ctx context.Context, path, contentType string, payload []byte, limit int64) ([]byte, error) {
	method := http.MethodGet
	if payload != nil {
		method = http.MethodPost
	}
	req, err := http.NewRequestWithContext(ctx, method, c.origin+path, bytes.NewReader(payload))
	if err != nil {
		return nil, BadAuthRequest("VoiceStudio 渠道地址无效")
	}
	ApplyDefaultOutboundHeaders(req)
	if c.key != "" {
		req.Header.Set("Authorization", "Bearer "+c.key)
	}
	ApplyOutboundHeaders(req, c.headers)
	if contentType != "" {
		req.Header.Set("Content-Type", contentType)
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, NewAppError(http.StatusBadGateway, "无法连接 VoiceStudio，请检查服务或稍后重试")
	}
	defer resp.Body.Close()
	if resp.StatusCode == 404 && strings.HasPrefix(path, "/profiles/") {
		return nil, NotFound("VoiceStudio 音色或录音已失联，请刷新声音库")
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, NewAppError(http.StatusBadGateway, fmt.Sprintf("VoiceStudio 请求失败（HTTP %d），请检查音色与引擎", resp.StatusCode))
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, limit+1))
	if err != nil || len(data) == 0 || int64(len(data)) > limit {
		return nil, NewAppError(http.StatusBadGateway, "VoiceStudio 返回内容为空、不完整或过大")
	}
	return data, nil
}

type studioProfile struct {
	ID         string          `json:"id"`
	Name       string          `json:"name"`
	Kind       string          `json:"kind"`
	Language   string          `json:"language"`
	RefText    string          `json:"ref_text"`
	Instruct   string          `json:"instruct"`
	Seed       *int64          `json:"seed"`
	RefPath    string          `json:"ref_audio_path"`
	LockedPath string          `json:"locked_audio_path"`
	IsLocked   json.RawMessage `json:"is_locked"`
}

func (c *voiceStudioClient) profiles(ctx context.Context) ([]studioProfile, error) {
	data, err := c.request(ctx, "/profiles", "", nil, 4<<20)
	if err != nil {
		return nil, err
	}
	var profiles []studioProfile
	if json.Unmarshal(data, &profiles) != nil || profiles == nil {
		return nil, NewAppError(http.StatusBadGateway, "VoiceStudio 音色清单无效")
	}
	return profiles, nil
}

type studioSnapshot struct {
	profile    studioProfile
	wav        []byte
	durationMs int64
	key        string
}

func (c *voiceStudioClient) snapshot(ctx context.Context, id string) (*studioSnapshot, error) {
	if !voiceStudioID.MatchString(id) {
		return nil, BadAuthRequest("VoiceStudio 音色编号无效")
	}
	route := "/profiles/" + id
	data, err := c.request(ctx, route, "", nil, 256<<10)
	if err != nil {
		return nil, err
	}
	var profile studioProfile
	if json.Unmarshal(data, &profile) != nil || profile.ID != id {
		return nil, NewAppError(http.StatusBadGateway, "VoiceStudio 未返回所选的声音档案")
	}
	if profile.Kind != "clone" || strings.TrimSpace(profile.RefText) == "" {
		return nil, BadAuthRequest("请先在 VoiceStudio 将音色固定为带逐字稿的克隆档案")
	}
	wav, err := c.request(ctx, route+"/audio", "", nil, voiceStudioMaxWAV)
	if err != nil {
		return nil, err
	}
	duration, err := studioWAVDuration(wav)
	if err != nil {
		return nil, err
	}
	// 名称调整不改变声音。录音、逐字稿、锁定状态、供方地址或参数改变都需要重新确认。
	config, err := json.Marshal([]any{c.origin, voiceStudioEngine, profile.Language, profile.RefText, profile.Instruct, profile.Seed, profile.RefPath, profile.LockedPath, profile.IsLocked, sha256.Sum256(wav)})
	if err != nil {
		return nil, NewAppError(http.StatusBadGateway, "VoiceStudio 音色参数不完整")
	}
	key := fmt.Sprintf("vs1:%s:%s:%x", c.channelID, profile.ID, sha256.Sum256(config))
	return &studioSnapshot{profile: profile, wav: wav, durationMs: duration, key: key}, nil
}

func studioWAVDuration(data []byte) (int64, error) {
	pcm, err := decodeDialogueWAV(data)
	if err != nil {
		return 0, BadAuthRequest(err.Error())
	}
	for _, sample := range pcm.samples {
		if sample != 0 {
			return pcm.durationMs(), nil
		}
	}
	return 0, BadAuthRequest("录音中只有静音，请重新选择有声片段")
}

func (c *voiceStudioClient) createClone(ctx context.Context, name, refText string, wav []byte) (string, error) {
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for k, v := range map[string]string{"name": name, "kind": "clone", "ref_text": refText, "language": "zh"} {
		if err := writer.WriteField(k, v); err != nil {
			return "", err
		}
	}
	file, err := writer.CreateFormFile("ref_audio", "voice.wav")
	if err != nil {
		return "", err
	}
	if _, err = file.Write(wav); err != nil {
		return "", err
	}
	if err = writer.Close(); err != nil {
		return "", err
	}
	data, err := c.request(ctx, "/profiles", writer.FormDataContentType(), body.Bytes(), 256<<10)
	if err != nil {
		return "", err
	}
	var profile studioProfile
	if json.Unmarshal(data, &profile) != nil || !voiceStudioID.MatchString(profile.ID) {
		return "", NewAppError(http.StatusBadGateway, "创建结果不明确，请先刷新 VoiceStudio 档案")
	}
	return profile.ID, nil
}
