package app

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"yingce/backend/internal/model"
)

func testStudioService(t *testing.T, target string) *Service {
	t.Helper()
	t.Setenv("CANVAS_ALLOWED_PRIVATE_UPSTREAM_HOSTS", "127.0.0.1")
	svc, db := newChannelModelTestService(t)
	if err := db.AutoMigrate(
		&model.VoiceProfile{}, &model.UserOSSSetting{}, &model.StorageLocation{}, &model.UserDailyUploadUsage{},
		&model.Resource{}, &model.ResourceOffloadJob{}, &model.UploadReservation{}, &model.UploadStorageLock{},
		&model.UserStorageGrant{}, &model.UserStorageState{}, &model.UserDailyActivity{},
	); err != nil {
		t.Fatal(err)
	}
	for _, v := range []any{
		&model.User{ID: "owner", Username: "owner", Role: model.UserRoleAdmin, Status: model.UserStatusActive},
		&model.User{ID: "guest", Username: "guest", Role: model.UserRoleUser, Status: model.UserStatusActive},
		&model.ModelChannel{ID: "vs", Name: "VoiceStudio", Scope: model.ChannelScopeSystem, Enabled: true, BaseURL: target},
		&model.ChannelModel{ID: "tts", ChannelID: "vs", ModelKey: "indextts2", ProviderModelKey: "indextts2", Capability: "audio", Protocol: model.ChannelInterfaceOpenAIAudio, Enabled: true},
	} {
		if err := db.Create(v).Error; err != nil {
			t.Fatal(err)
		}
	}
	return svc
}

func testStudioWAV(amplitude int16) []byte {
	samples := make([]int16, dialogueRate/2)
	samples[0] = amplitude
	return encodeDialogueWAV(samples)
}

func TestIndexTTSSpeechUsesLocalEmotionOnly(t *testing.T) {
	cfg := providerConfig{BaseURL: "http://127.0.0.1:3900", Model: "indextts2", InterfaceType: "openai-audio"}
	body := map[string]any{"model": "indextts2", "voice": "actor123", "instructions": "  疑惑  "}
	remote := cfg
	remote.BaseURL = "https://example.com"
	if err := prepareIndexTTSSpeech(remote, body); err != nil || body["description"] != nil || body["instructions"] == nil {
		t.Fatal("其他供应商的语音参数不应改变")
	}
	if err := prepareIndexTTSSpeech(cfg, body); err != nil || body["description"] != "疑惑" || body["instructions"] != nil || body["voice"] != "actor123" {
		t.Fatalf("IndexTTS 情绪映射异常 %+v %v", body, err)
	}
	delete(body, "description")
	if err := prepareIndexTTSSpeech(cfg, body); err != nil || body["description"] != nil {
		t.Fatal("没有情绪描述时应保留参考音色")
	}
	for _, voice := range []string{"", "default", "Alloy", "nova"} {
		body["voice"] = voice
		if prepareIndexTTSSpeech(cfg, body) == nil {
			t.Fatalf("缺少参考音时不应提交 %q", voice)
		}
	}
}

func TestVoiceStudioImportSpeakAndDetectChangedVersion(t *testing.T) {
	ctx := context.Background()
	var speech, revision atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		profile := studioProfile{ID: "actor123", Name: "徐牧", Kind: "clone", Language: "zh", RefText: "城北见"}
		switch r.URL.Path {
		case "/profiles":
			profiles := []studioProfile{}
			if revision.Load() < 2 {
				profiles = append(profiles, profile)
			}
			_ = json.NewEncoder(w).Encode(profiles)
		case "/profiles/actor123":
			if revision.Load() == 2 {
				http.NotFound(w, r)
				return
			}
			_ = json.NewEncoder(w).Encode(profile)
		case "/profiles/actor123/audio":
			_, _ = w.Write(testStudioWAV(int16(333 + revision.Load())))
		case "/v1/audio/speech":
			speech.Add(1)
			var body map[string]any
			if err := json.NewDecoder(r.Body).Decode(&body); err != nil || r.Method != "POST" || body["input"] != "明早动身。" || body["voice"] != "actor123" || body["model"] != "indextts2" || body["description"] != "平静" || body["instruct"] != nil || body["response_format"] != "wav" {
				t.Errorf("语音请求字段不符 %#v", body)
			}
			_, _ = w.Write(testStudioWAV(222))
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	svc := testStudioService(t, provider.URL+"/v1")
	if _, err := svc.VoiceStudioProfiles(ctx, "guest"); err == nil {
		t.Fatal("用户可读取共享档案")
	}
	req := VoiceStudioImportRequest{ChannelID: "vs", RemoteID: "actor123", Name: "徐牧 v1"}
	first, err := svc.ImportVoiceStudio(ctx, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	if first.SampleResourceID == "" || first.VoiceKey != "actor123" || first.Provider != "voicestudio" || len(first.CompatibleModels) != 1 || first.CompatibleModels[0] != "indextts2" {
		t.Fatalf("导入档案不完整 %+v", first)
	}
	again, err := svc.ImportVoiceStudio(ctx, "owner", req)
	if err != nil || again.ID != first.ID {
		t.Fatalf("重复导入未复用同一版本 %v, %v", again, err)
	}
	catalog, err := svc.VoiceStudioProfiles(ctx, "owner")
	if err != nil || catalog.Model != "indextts2" || len(catalog.Bindings) != 1 || catalog.Bindings[0].Status != "ready" || catalog.Profiles[0].VoiceProfileID != first.ID {
		t.Fatalf("绑定状态不符 %+v %v", catalog, err)
	}
	if _, err = svc.SynthesizeVoiceStudio(ctx, "guest", first.ID, "明早动身。", "平静"); err == nil {
		t.Fatal("跨账号使用音色")
	}
	resource, err := svc.SynthesizeVoiceStudio(ctx, "owner", first.ID, "明早动身。", "平静")
	if err != nil {
		t.Fatal(err)
	}
	if resource.Kind != "audio" || resource.DurationMs != 500 || resource.UserID != "owner" {
		t.Fatalf("音频资源不完整 %+v", resource)
	}
	_, stream, err := svc.OpenResource("owner", resource.ID)
	if err != nil {
		t.Fatal(err)
	}
	defer stream.Close()
	raw, err := io.ReadAll(stream)
	if err != nil || !bytes.Equal(raw, testStudioWAV(222)) {
		t.Fatal("成品音频未按原样保存")
	}
	revision.Store(1)
	catalog, err = svc.VoiceStudioProfiles(ctx, "owner")
	if err != nil || catalog.Bindings[0].Status != "changed" || catalog.Profiles[0].VoiceProfileID != "" {
		t.Fatalf("录音变更未检出 %+v %v", catalog, err)
	}
	if _, err = svc.SynthesizeVoiceStudio(ctx, "owner", first.ID, "明早动身。", "平静"); err == nil {
		t.Fatal("使用已改变的声音合成")
	}
	req.Name = "徐牧 v2"
	second, err := svc.ImportVoiceStudio(ctx, "owner", req)
	if err != nil || second.ID == first.ID || second.SampleResourceID == first.SampleResourceID {
		t.Fatalf("未保留独立版本 %+v %v", second, err)
	}
	revision.Store(2)
	catalog, err = svc.VoiceStudioProfiles(ctx, "owner")
	if err != nil || len(catalog.Bindings) != 2 || catalog.Bindings[1].Status != "missing" {
		t.Fatalf("失联状态不符 %+v %v", catalog, err)
	}
	if _, err = svc.SynthesizeVoiceStudio(ctx, "owner", second.ID, "明早动身。", "平静"); err == nil || speech.Load() != 1 {
		t.Fatal("音色失联后仍请求了合成")
	}
}

func TestVoiceStudioPublishCloneAndRetry(t *testing.T) {
	ctx := context.Background()
	wav := testStudioWAV(870)
	profile := studioProfile{ID: "sihu1", Name: "司虎", Kind: "clone", RefText: "牧哥儿", Language: "zh"}
	var posts atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/profiles":
			if r.Method == "GET" {
				existing := []studioProfile{}
				if posts.Load() > 0 {
					existing = append(existing, profile)
				}
				_ = json.NewEncoder(w).Encode(existing)
				return
			}
			posts.Add(1)
			file, _, err := r.FormFile("ref_audio")
			if err != nil {
				t.Error(err)
				http.Error(w, "invalid multipart", 400)
				return
			}
			defer file.Close()
			data, err := io.ReadAll(file)
			if err != nil || !bytes.Equal(data, wav) || r.FormValue("kind") != "clone" || r.FormValue("name") != profile.Name || r.FormValue("ref_text") != profile.RefText {
				t.Error("提交的档案参数有误")
			}
			_ = json.NewEncoder(w).Encode(profile)
		case "/profiles/sihu1":
			_ = json.NewEncoder(w).Encode(profile)
		case "/profiles/sihu1/audio":
			_, _ = w.Write(wav)
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer provider.Close()
	svc := testStudioService(t, provider.URL)
	upload := func(user string) string {
		sample, err := svc.UploadGeneratedResourceFile(user, "ref.wav", int64(len(wav)), "audio", 0, 0, 500, bytes.NewReader(wav))
		if err != nil {
			t.Fatal(err)
		}
		return sample.ID
	}
	req := VoiceStudioPublishRequest{ChannelID: "vs", SampleResourceID: upload("guest"), Name: profile.Name, RefText: profile.RefText, Confirmed: true}
	if _, err := svc.PublishVoiceStudio(ctx, "owner", req); err == nil {
		t.Fatal("允许使用其他用户的录音")
	}
	req.SampleResourceID = upload("owner")
	req.Confirmed = false
	if _, err := svc.PublishVoiceStudio(ctx, "owner", req); err == nil || posts.Load() != 0 {
		t.Fatal("未确认即发布档案")
	}
	req.Confirmed = true
	first, err := svc.PublishVoiceStudio(ctx, "owner", req)
	if err != nil {
		t.Fatal(err)
	}
	again, err := svc.PublishVoiceStudio(ctx, "owner", req)
	if err != nil || first.ID != again.ID || posts.Load() != 1 {
		t.Fatalf("重试重复创建 %+v %v", again, err)
	}
	req.RefText = "其他台词"
	if _, err = svc.PublishVoiceStudio(ctx, "owner", req); err == nil || posts.Load() != 1 {
		t.Fatal("同名档案被覆盖")
	}
}

func TestVoiceStudioRejectUnsafeOrUnusableInput(t *testing.T) {
	ctx := context.Background()
	var requested atomic.Int32
	provider := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requested.Add(1)
		switch r.URL.Path {
		case "/profiles/designed":
			_, _ = io.WriteString(w, `{"id":"designed","kind":"design","ref_text":"测试"}`)
		case "/profiles/redirect":
			http.Redirect(w, r, "/profiles/designed", 302)
		default:
			t.Errorf("不应请求 %s", r.URL.Path)
		}
	}))
	defer provider.Close()
	svc := testStudioService(t, provider.URL)
	for _, test := range []VoiceStudioImportRequest{{ChannelID: "other", RemoteID: "x"}, {ChannelID: "vs", RemoteID: "../speech"}, {ChannelID: "vs", RemoteID: "designed"}, {ChannelID: "vs", RemoteID: "redirect"}, {ChannelID: "vs", Name: strings.Repeat("语", 81), RemoteID: "x"}} {
		if _, err := svc.ImportVoiceStudio(ctx, "owner", test); err == nil {
			t.Fatalf("异常档案被接受 %+v", test)
		}
	}
	if requested.Load() != 2 {
		t.Fatal("发生额外的上游请求")
	}
	for _, buf := range [][]byte{testStudioWAV(0), []byte("bad data"), testStudioWAV(9)[:50]} {
		if _, err := studioWAVDuration(buf); err == nil {
			t.Fatal("无效音频被接受")
		}
	}
}
