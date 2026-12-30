package app

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode/utf8"

	"yingce/backend/internal/model"
	"yingce/backend/internal/repository"
)

// 试音保存为单句版本，只有显式采用才替换剧情段当前的成品音轨。
type dialogueRecording struct {
	CastID         string `json:"castId"`
	VoiceProfileID string `json:"voiceProfileId"`
	Instruct       string `json:"instruct"`
	ResourceID     string `json:"resourceId"`
	DurationMs     int64  `json:"durationMs"`
	Script         string `json:"script"`
}

type segmentDialogue struct {
	Mode            string                       `json:"mode"`
	Lines           map[string]dialogueRecording `json:"lines"`
	TrackResourceID string                       `json:"trackResourceId,omitempty"`
	Script          string                       `json:"script,omitempty"`
	Mix             string                       `json:"mix,omitempty"`
}

type DramaDialogueRequest struct {
	SegmentID        string `json:"segmentId"`
	Action           string `json:"action"`
	ExpectedRevision *int64 `json:"expectedRevision"`
	ShotID           string `json:"shotId"`
	CastID           string `json:"castId"`
	Instruct         string `json:"instruct"`
}

type dialogueLineView struct {
	ShotID         string `json:"shotId"`
	Position       int    `json:"position"`
	Speaker        string `json:"speaker"`
	CastID         string `json:"castId"`
	VoiceProfileID string `json:"voiceProfileId"`
	VoiceName      string `json:"voiceName"`
	Text           string `json:"text"`
	Instruct       string `json:"instruct"`
	ResourceID     string `json:"resourceId"`
	DurationMs     int64  `json:"durationMs"`
	AvailableMs    int64  `json:"availableMs"`
	Issue          string `json:"issue"`
	startMs        int64
}

type DramaDialogueView struct {
	SegmentID       string             `json:"segmentId"`
	Revision        int64              `json:"revision"`
	Mode            string             `json:"mode"`
	Lines           []dialogueLineView `json:"lines"`
	TrackResourceID string             `json:"trackResourceId"`
	TrackDirty      bool               `json:"trackDirty"`
	Issue           string             `json:"issue"`
	CanDrive        bool               `json:"canDrive"`
}

type dramaDialogueSession struct {
	segment     model.DramaSegment
	shots       []model.DramaShot
	casts       map[string]model.DramaCast
	voices      map[string]model.VoiceProfile
	state       segmentDialogue
	choice      DramaModelChoice
	settings    DramaSettings
	passthrough bool
}

func parseSegmentDialogue(raw string) (segmentDialogue, error) {
	d := segmentDialogue{Mode: "native"}
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &d); err != nil || (d.Mode != "fixed" && d.Mode != "silent" && d.Mode != "native") ||
			(d.Mode != "native" && (d.TrackResourceID == "" || d.Script == "")) {
			return d, errors.New("本段配音记录异常，请检查后重新应用")
		}
	}
	if d.Lines == nil {
		d.Lines = map[string]dialogueRecording{}
	}
	return d, nil
}

func dialogueDigest(value any) string {
	buf, _ := json.Marshal(value)
	return fmt.Sprintf("%x", sha256.Sum256(buf))
}

func dialogueLineKey(shot model.DramaShot) string {
	return dialogueDigest([]string{shot.ID, shot.Speaker, shot.Dialogue})
}

func dialogueScriptKey(shots []model.DramaShot) string {
	parts := make([]string, 0, len(shots))
	for _, shot := range shots {
		parts = append(parts, fmt.Sprintf("%s/%d", dialogueLineKey(shot), shot.DurationMs))
	}
	return dialogueDigest(parts)
}

func (s *Service) dialogueSession(userID, projectID, episodeID string, index int) (dramaDialogueSession, error) {
	var d dramaDialogueSession
	project, p, err := s.dramaForUser(userID, projectID)
	if err != nil {
		return d, err
	}
	episode, err := s.repo.DramaEpisode(project.ID, episodeID)
	if err != nil {
		return d, dramaLookupError(err)
	}
	rows, err := s.repo.DramaSegments(episode.ID)
	if err != nil {
		return d, err
	}
	for _, row := range rows {
		if row.SegmentIndex == index && row.ProjectID == project.ID {
			d.segment = row
			break
		}
	}
	if d.segment.ID == "" {
		return d, BadAuthRequest("找不到该剧情段")
	}
	d.state, err = parseSegmentDialogue(d.segment.DialogueJSON)
	if err != nil {
		return d, BadAuthRequest(err.Error())
	}
	shots, err := s.repo.DramaShots(episode.ID)
	if err != nil {
		return d, err
	}
	for _, shot := range shots {
		if shot.ProjectID == project.ID && shot.SegmentIndex == index {
			d.shots = append(d.shots, shot)
		}
	}
	if len(d.shots) == 0 {
		return d, BadAuthRequest("本段没有分镜")
	}
	casts, err := s.repo.DramaCasts(project.ID)
	if err != nil {
		return d, err
	}
	d.casts = map[string]model.DramaCast{}
	for _, c := range casts {
		if c.Kind == "character" && c.ParentID == "" {
			d.casts[c.ID] = c
		}
	}
	voices, err := s.repo.VoiceProfiles(userID)
	if err != nil {
		return d, err
	}
	d.voices = map[string]model.VoiceProfile{}
	for _, v := range voices {
		if v.Provider == "voicestudio" && v.Status == "active" {
			d.voices[v.ID] = v
		}
	}
	d.settings = parseDramaSettings(p.SettingsJSON)
	d.choice = segmentVideoChoice(d.segment, d.settings.Models.Video)
	d.passthrough = episode.Passthrough
	return d, nil
}

func (d *dramaDialogueSession) lines() ([]dialogueLineView, int64) {
	result := []dialogueLineView{}
	speakers := dramaSpeakerIndex(d.casts)
	var elapsed int64
	for _, shot := range d.shots {
		start := elapsed
		elapsed += shot.DurationMs
		if strings.TrimSpace(shot.Dialogue) == "" {
			continue
		}
		id, _ := speakers.Lookup(shot.Speaker)
		old := d.state.Lines[shot.ID]
		match := old.Script == dialogueLineKey(shot)
		if match && old.CastID != "" {
			id = old.CastID
		}
		cast, found := d.casts[id]
		voice, ok := d.voices[cast.VoiceProfileID]
		line := dialogueLineView{ShotID: shot.ID, Position: shot.Position, Speaker: shot.Speaker, Text: shot.Dialogue, CastID: cast.ID, VoiceProfileID: voice.ID, VoiceName: voice.Name, startMs: start, AvailableMs: max(0, min(shot.DurationMs, 4458-start))}
		if match {
			line.Instruct = old.Instruct
		}
		switch {
		case !found:
			line.Issue = "请选择说话角色"
		case !ok:
			line.Issue = "请先为角色绑定 VoiceStudio 固定声音"
		case old.ResourceID != "" && (!match || old.VoiceProfileID != voice.ID):
			line.Issue = "台词或角色音色已变，请重新试音"
		case old.ResourceID != "":
			line.ResourceID, line.DurationMs = old.ResourceID, old.DurationMs
			if line.DurationMs > line.AvailableMs {
				line.Issue = "录音超过镜头可用时长，请缩短台词或调整分镜"
			}
		}
		result = append(result, line)
	}
	return result, elapsed
}

func (s *Service) dialogueView(d *dramaDialogueSession) DramaDialogueView {
	lines, total := d.lines()
	state := d.state
	v := DramaDialogueView{SegmentID: d.segment.ID, Revision: d.segment.Revision, Mode: state.Mode, Lines: lines, TrackResourceID: state.TrackResourceID}
	v.TrackDirty = state.Mode != "native" && (state.Script != dialogueScriptKey(d.shots) || state.Mode == "fixed" && state.Mix != dialogueDigest(state.Lines))
	if state.Mode == "fixed" {
		for _, line := range lines {
			if line.ResourceID == "" || line.Issue != "" {
				v.TrackDirty = true
			}
		}
	}
	profile, err := s.dramaVideoProfile(d.choice)
	if err != nil || !supportsDialogue(profile) {
		v.Issue = "采用成品音轨需要选择本机 h3-action，仍可先逐句试听"
		return v
	}
	if d.choice.ChannelID != "" {
		channel, e := s.repo.SystemChannel(d.choice.ChannelID)
		if e != nil || !isLocalH3Adapter(channel.BaseURL) || channel.ProxyURL != "" {
			v.Issue = "只允许将成品对白交给本机 5683 适配器，请检查渠道"
			return v
		}
	}
	draft := dramaSegmentDraft{passthrough: d.passthrough, view: DramaSegmentView{DurationMs: total}}
	seconds, err := draft.requestSeconds(d.settings, profile.Durations)
	if err != nil || seconds < 1 || seconds > 5 || total <= 0 || total > 5000 {
		v.Issue = "本机 h3-action 单段只接受 1–5 秒请求，最多生成 4.458 秒，请先拆段或调整剧情段时长"
		return v
	}
	v.CanDrive = true
	return v
}

func (s *Service) GetDramaDialogue(userID, projectID, episodeID string, index int) (DramaDialogueView, error) {
	d, err := s.dialogueSession(userID, projectID, episodeID, index)
	if err != nil {
		return DramaDialogueView{}, err
	}
	return s.dialogueView(&d), nil
}

func (s *Service) UpdateDramaDialogue(ctx context.Context, userID, projectID, episodeID string, index int, req DramaDialogueRequest) (DramaDialogueView, error) {
	d, err := s.dialogueSession(userID, projectID, episodeID, index)
	if err != nil {
		return DramaDialogueView{}, err
	}
	if req.SegmentID != d.segment.ID || req.ExpectedRevision == nil || *req.ExpectedRevision != d.segment.Revision {
		return DramaDialogueView{}, dramaSegmentChangedError()
	}
	if d.segment.VideoStatus == model.DramaMediaQueued || d.segment.VideoStatus == model.DramaMediaRunning || d.segment.PromptStatus == model.DramaMediaQueued || d.segment.PromptStatus == model.DramaMediaRunning {
		return DramaDialogueView{}, BadAuthRequest("该段正在生成，请稍后再保存配音")
	}
	view := s.dialogueView(&d)
	var resource *model.Resource
	switch req.Action {
	case "render":
		resource, err = s.renderDialogueLine(ctx, userID, &d, req)
	case "apply", "silent":
		if !view.CanDrive {
			return view, BadAuthRequest(view.Issue)
		}
		if (req.Action == "apply" && view.Mode == "fixed" || req.Action == "silent" && view.Mode == "silent") && !view.TrackDirty {
			return view, nil
		}
		resource, err = s.mixDramaDialogue(userID, &d, view.Lines, req.Action == "silent")
	case "native":
		if view.Mode == "native" {
			return view, nil
		}
		d.state = segmentDialogue{Mode: "native", Lines: d.state.Lines}
	default:
		return view, BadAuthRequest("未知的配音操作")
	}
	if err != nil {
		return view, err
	}
	if err := ctx.Err(); err != nil {
		return view, err
	}
	var take *model.DramaTake
	if resource != nil {
		kind := "dialogue_track"
		caption := "静音"
		if req.Action == "render" {
			kind = "dialogue"
			caption = fmt.Sprintf("镜头 %s · %s", req.ShotID, d.state.Lines[req.ShotID].VoiceProfileID)
		} else if req.Action == "apply" {
			caption = "已采用对白"
		}
		take = &model.DramaTake{ID: newID(), ProjectID: d.segment.ProjectID, OwnerID: d.segment.ID, Kind: kind, ResourceID: resource.ID, Prompt: caption, DurationMs: resource.DurationMs, CreatedAt: time.Now()}
	}
	buf, err := json.Marshal(d.state)
	if err != nil {
		return view, err
	}
	if err := s.repo.SaveDramaDialogue(d.segment, string(buf), take, req.Action != "render"); err != nil {
		if errors.Is(err, repository.ErrDramaSegmentEditConflict) {
			return view, dramaSegmentChangedError()
		}
		return view, err
	}
	return s.GetDramaDialogue(userID, projectID, episodeID, index)
}

func (s *Service) renderDialogueLine(ctx context.Context, userID string, d *dramaDialogueSession, req DramaDialogueRequest) (*model.Resource, error) {
	instruct := strings.TrimSpace(req.Instruct)
	if utf8.RuneCountInString(instruct) > 200 {
		return nil, BadAuthRequest("演绎指导最多 200 字")
	}
	for _, shot := range d.shots {
		if shot.ID != req.ShotID || strings.TrimSpace(shot.Dialogue) == "" {
			continue
		}
		castID := req.CastID
		if castID == "" {
			castID, _ = dramaSpeakerIndex(d.casts).Lookup(shot.Speaker)
		}
		cast, ok := d.casts[castID]
		if !ok {
			return nil, BadAuthRequest("请选择本剧的说话角色")
		}
		voice, ok := d.voices[cast.VoiceProfileID]
		if !ok {
			return nil, BadAuthRequest("请先为该角色绑定 VoiceStudio 固定声音")
		}
		res, err := s.SynthesizeVoiceStudio(ctx, userID, voice.ID, strings.TrimSpace(shot.Dialogue), instruct)
		if err != nil {
			return nil, err
		}
		d.state.Lines[shot.ID] = dialogueRecording{CastID: cast.ID, VoiceProfileID: voice.ID, Script: dialogueLineKey(shot), Instruct: instruct, ResourceID: res.ID, DurationMs: res.DurationMs}
		return res, nil
	}
	return nil, BadAuthRequest("请选择本段有台词的镜头")
}

func (s *Service) readDialogueWAV(userID, id string) ([]byte, error) {
	resource, r, err := s.OpenResource(userID, id)
	if err != nil {
		return nil, err
	}
	defer r.Close()
	const maxWAV = 5 << 20
	if resource.Status != model.ResourceStatusReady || resource.Kind != "audio" || resource.Size > maxWAV {
		return nil, errors.New("本段对白音频不可用")
	}
	data, err := io.ReadAll(io.LimitReader(r, maxWAV+1))
	if err != nil || len(data) > maxWAV {
		return nil, errors.New("读取本段对白失败")
	}
	return data, nil
}

func (s *Service) mixDramaDialogue(userID string, d *dramaDialogueSession, lines []dialogueLineView, silent bool) (*model.Resource, error) {
	var total int64
	for _, shot := range d.shots {
		if shot.DurationMs <= 0 || shot.DurationMs > 5000 {
			return nil, BadAuthRequest("镜头时长无效")
		}
		total += shot.DurationMs
	}
	if total <= 0 || total > 5000 {
		return nil, BadAuthRequest("请先拆分超过 5 秒的剧情段")
	}
	pcm := make([]int16, min(total, 4458)*dialogueRate/1000)
	mode := "silent"
	if !silent {
		mode = "fixed"
		if len(lines) == 0 {
			return nil, BadAuthRequest("本段没有台词，可选择静音")
		}
		for _, line := range lines {
			if line.Issue != "" {
				return nil, BadAuthRequest(line.Issue)
			}
			if line.ResourceID == "" {
				return nil, BadAuthRequest("请先合成本段每句对白")
			}
			raw, err := s.readDialogueWAV(userID, line.ResourceID)
			if err != nil {
				return nil, BadAuthRequest("找不到对应试音，请重新合成")
			}
			voice, err := decodeDialogueWAV(raw)
			if err != nil {
				return nil, BadAuthRequest(err.Error())
			}
			if err = placeDialogue(pcm, line.startMs, line.AvailableMs, voice); err != nil {
				return nil, BadAuthRequest(err.Error())
			}
		}
	}
	wav := encodeDialogueWAV(pcm)
	res, err := s.UploadGeneratedResourceFile(userID, "本段对白.wav", int64(len(wav)), "audio", 0, 0, min(total, 4458), bytes.NewReader(wav))
	if err != nil {
		return nil, err
	}
	d.state.Mode, d.state.TrackResourceID = mode, res.ID
	d.state.Script, d.state.Mix = dialogueScriptKey(d.shots), dialogueDigest(d.state.Lines)
	return res, nil
}
