package app

import (
	"context"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync/atomic"
	"testing"

	"yingce/backend/internal/model"
	"yingce/backend/internal/production"
)

func TestDialogueWAVBoundaries(t *testing.T) {
	wav := encodeDialogueWAV([]int16{200, 400, -100, -300})
	binary.LittleEndian.PutUint16(wav[22:], 2)
	binary.LittleEndian.PutUint16(wav[32:], 4)
	binary.LittleEndian.PutUint32(wav[24:], 24000)
	p, err := decodeDialogueWAV(wav)
	if err != nil || len(p.samples) != 2 || p.samples[0] != 300 || p.samples[1] != -200 {
		t.Fatalf("decode: %+v %v", p, err)
	}
	dest := make([]int16, 100)
	if err = placeDialogue(dest, 1, 1, p); err != nil || dest[48] != 300 || dest[49] != 50 || dest[50] != -200 || dest[47] != 0 || dest[52] != 0 {
		t.Fatalf("resample: %v %v", dest, err)
	}
	if placeDialogue(dest[:49], 1, 1, p) == nil {
		t.Fatal("must reject truncation")
	}
	for _, buf := range [][]byte{nil, wav[:30], wav[:len(wav)-1], encodeDialogueWAV(nil), []byte("invalid RIFF")} {
		if _, err := decodeDialogueWAV(buf); err == nil {
			t.Fatal("invalid wav accepted")
		}
	}
}

func TestDramaDialogueFixedTrackToH3(t *testing.T) {
	ctx := context.Background()
	var renders atomic.Int32
	vs := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/profiles/xu", "/profiles/hu":
			_ = json.NewEncoder(w).Encode(studioProfile{ID: strings.TrimPrefix(r.URL.Path, "/profiles/"), Name: "角色", Kind: "clone", Language: "zh", RefText: "试读"})
		case "/profiles/xu/audio", "/profiles/hu/audio":
			_, _ = w.Write(testStudioWAV(999))
		case "/v1/audio/speech":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			amplitude := int16(100)
			if body["voice"] == "hu" {
				amplitude = 200
			}
			if body["model"] != "indextts2" || body["instruct"] != nil {
				t.Errorf("逐句配音未使用 IndexTTS 协议 %#v", body)
			}
			if body["description"] == "低声" {
				amplitude = 300
			}
			renders.Add(1)
			_, _ = w.Write(testStudioWAV(amplitude))
		default:
			t.Errorf("unexpected request %s", r.URL.Path)
			http.NotFound(w, r)
		}
	}))
	defer vs.Close()
	t.Setenv("CANVAS_ALLOWED_PRIVATE_UPSTREAM_HOSTS", "127.0.0.1")
	s, fake := newDramaTestService(t)
	s.dataDir = channelTestDataDir(t)
	db := fake.db
	const uid = "usr-drama"
	if err := db.Model(&model.User{}).Where("id = ?", uid).Updates(map[string]any{"role": model.UserRoleAdmin, "status": model.UserStatusActive}).Error; err != nil {
		t.Fatal(err)
	}
	settings := DramaSettings{Models: fakeDramaModels}
	settings.AspectRatio = "9:16"
	settings.Storyboard.SegmentMode, settings.Storyboard.SegmentSeconds = production.SegmentFixed, 4
	settings.Models.Video = DramaModelChoice{ChannelID: "local", ModelKey: "h3-action"}
	video := dramaVideoFixture()
	video.Duration = VideoDurationConfig{Selection: "range", Min: 1, Max: 15, Step: 1, Default: 6}
	video.Operations = []string{"text_to_video", "image_to_video"}
	video.GenerateAudio = VideoBooleanConfig{}
	capJSON, _ := json.Marshal(ModelCapabilityConfig{Version: 1, Video: &video})
	for _, row := range []any{
		&model.ModelChannel{ID: "vs", Scope: model.ChannelScopeSystem, Name: "VoiceStudio", Enabled: true, BaseURL: vs.URL},
		&model.ChannelModel{ID: "vsm", ChannelID: "vs", ModelKey: "indextts2", Capability: "audio", Protocol: model.ChannelInterfaceOpenAIAudio, Enabled: true},
		&model.ModelChannel{ID: "local", Scope: model.ChannelScopeSystem, Name: "ComfyUI", Enabled: true, BaseURL: "http://127.0.0.1:5683"},
		&model.ChannelModel{ID: "h3", ChannelID: "local", ModelKey: "h3-action", Capability: "video", Protocol: dialogueProtocol, Enabled: true, CapabilityConfigJSON: string(capJSON)},
		&model.Project{ID: "p", UserID: uid, Name: "配音试验"},
		&model.DramaProduction{ProjectID: "p", UserID: uid, SettingsJSON: encodeDramaSettings(settings)},
		&model.DramaEpisode{ID: "e", ProjectID: "p", Number: 1},
		&model.DramaSegment{ID: "s", ProjectID: "p", EpisodeID: "e", Revision: 2, VideoStatus: model.DramaMediaReady, VideoResourceID: "original", PromptStatus: model.DramaMediaReady, VideoPrompt: "两人交谈"},
		&model.DramaShot{ID: "a", ProjectID: "p", EpisodeID: "e", Speaker: "牧哥儿", Dialogue: "跟我来。", DurationMs: 2000, Position: 1},
		&model.DramaShot{ID: "b", ProjectID: "p", EpisodeID: "e", Speaker: "司虎", Dialogue: "好。", DurationMs: 2000, Position: 2},
	} {
		if err := db.Create(row).Error; err != nil {
			t.Fatal(err)
		}
	}
	for _, role := range []struct{ id, name string }{{"xu", "徐牧"}, {"hu", "司虎"}} {
		profile, err := s.ImportVoiceStudio(ctx, uid, VoiceStudioImportRequest{ChannelID: "vs", RemoteID: role.id, Name: role.name})
		if err != nil {
			t.Fatal(err)
		}
		c := model.DramaCast{ID: role.id, ProjectID: "p", Kind: "character", Name: role.name, VoiceProfileID: profile.ID, VoiceSampleResourceID: profile.SampleResourceID}
		if role.id == "xu" {
			c.AliasesJSON = `["牧哥儿"]`
		}
		if err = db.Create(&c).Error; err != nil {
			t.Fatal(err)
		}
	}
	if _, err := s.GetDramaDialogue("stranger", "p", "e", 0); err == nil {
		t.Fatal("cross-account dialogue")
	}
	v, err := s.GetDramaDialogue(uid, "p", "e", 0)
	if err != nil || !v.CanDrive || len(v.Lines) != 2 || v.Lines[0].CastID != "xu" || v.Mode != "native" {
		t.Fatalf("initial: %+v %v", v, err)
	}
	update := func(action, shot, instruct string) {
		t.Helper()
		v, err = s.UpdateDramaDialogue(ctx, uid, "p", "e", 0, DramaDialogueRequest{SegmentID: "s", Action: action, ShotID: shot, Instruct: instruct, ExpectedRevision: &v.Revision})
		if err != nil {
			t.Fatalf("%s: %v", action, err)
		}
	}
	if _, err = s.UpdateDramaDialogue(ctx, uid, "p", "e", 0, DramaDialogueRequest{SegmentID: "s", Action: "apply", ExpectedRevision: &v.Revision}); err == nil {
		t.Fatal("incomplete track accepted")
	}
	rev := v.Revision
	update("render", "a", "沉着")
	if _, err = s.UpdateDramaDialogue(ctx, uid, "p", "e", 0, DramaDialogueRequest{SegmentID: "s", Action: "render", ShotID: "a", ExpectedRevision: &rev}); err == nil {
		t.Fatal("stale request accepted")
	}
	update("render", "b", "爽快")
	current, _ := s.repo.DramaSegment("p", "s")
	if current.VideoStatus != model.DramaMediaReady || v.Mode != "native" {
		t.Fatal("preview changed existing production")
	}
	update("apply", "", "")
	if v.TrackDirty || v.Mode != "fixed" || v.TrackResourceID == "" {
		t.Fatalf("apply: %+v", v)
	}
	approved := v.TrackResourceID
	previousB := v.Lines[1].ResourceID
	update("render", "a", "低声")
	if !v.TrackDirty || v.TrackResourceID != approved || v.Lines[1].ResourceID != previousB || renders.Load() != 3 {
		t.Fatal("redub must preserve approved mix and untouched lines")
	}
	update("apply", "", "")
	current, _ = s.repo.DramaSegment("p", "s")
	if current.VideoStatus != model.DramaMediaStale || current.VideoResourceID != "original" {
		t.Fatal("expected preserved stale video")
	}
	d, err := s.dialogueSession(uid, "p", "e", 0)
	if err != nil {
		t.Fatal(err)
	}
	draft := dramaSegmentDraft{view: DramaSegmentView{DurationMs: 4000}, shots: d.shots}
	tail := fake.resource(uid, "image", "image/png")
	for _, prev := range []*model.DramaSegment{nil, {VideoStatus: model.DramaMediaReady, TailFrameResourceID: tail}} {
		req, _, audios, err := s.prepareDramaSegment(d.settings, draft, *current, prev, d.casts)
		if err != nil || req.DialogueMode != "fixed" || !strings.Contains(req.Header, "<Audio 1>") || len(audios) != 0 || (prev != nil && req.FirstFrameResourceID != tail) {
			t.Fatalf("prepare: %+v %v", req, err)
		}
		meta := map[string]any{"source": "drama_production", "domainProjectId": "p", "episodeId": "e", "shotId": "s", "videoEditOperation": req.Operation}
		i := canvasGenerationInput{Mode: "video", Config: providerConfig{InterfaceType: dialogueProtocol, Model: "h3-action", ChannelID: "local", BaseURL: "http://127.0.0.1:5683", VideoSeconds: "4", Size: "9:16", VQuality: "480p"}, Metadata: meta, Prompt: req.submissionPrompt(*current, meta), VideoCapability: &video}
		if prev != nil {
			i.ReferenceImages = []providerMedia{{ID: "first-frame", Role: "first_frame", URL: "https://example.test/tail.png"}}
		}
		if err = s.prepareDialogueTrack(uid, &i); err != nil {
			t.Fatal(err)
		}
		request := protocolRequestFromInput(i)
		spec := buildDramaReferenceSpec(t, i, request)
		if err = compileDramaReferenceRequest(i, request, &spec, dialogueProtocol); err != nil {
			t.Fatal(err)
		}
		if err = attachDialogueTrack(i, &spec); err != nil {
			t.Fatal(err)
		}
		body := spec.Body.(map[string]any)
		if body["audio_mode"] != "lock_source" || prev != nil && body["first_frame"] == nil {
			t.Fatalf("missing external mode or guide frame, op=%s", req.Operation)
		}
		wav, err := base64.StdEncoding.DecodeString(strings.TrimPrefix(body["audio"].(string), "data:audio/wav;base64,"))
		if err != nil {
			t.Fatal(err)
		}
		pcm, err := decodeDialogueWAV(wav)
		if err != nil || pcm.durationMs() != 4000 || pcm.samples[0] != 300 || pcm.samples[2*dialogueRate] != 200 || pcm.samples[dialogueRate] != 0 {
			t.Fatal("wrong line timings, sample leak or incorrect cast")
		}
		i.Config.BaseURL = "https://example.test"
		if err = s.prepareDialogueTrack(uid, &i); err == nil {
			t.Fatal("remote track delivery allowed")
		}
	}
	draft.shots[1].Dialogue = "台词修改"
	if _, _, _, err = s.prepareDramaSegment(d.settings, draft, *current, nil, d.casts); err == nil {
		t.Fatal("old audio reused after script edit")
	}
	update("silent", "", "")
	data, err := s.readDialogueWAV(uid, v.TrackResourceID)
	if err != nil || v.Mode != "silent" {
		t.Fatalf("silent %v", err)
	}
	for _, n := range data[44:] {
		if n != 0 {
			t.Fatal("silent contains speech")
		}
	}
	update("native", "", "")
	if v.Mode != "native" || v.TrackResourceID != "" || v.Lines[1].ResourceID != previousB {
		t.Fatal("could not restore native with drafts")
	}
}
