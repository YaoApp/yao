package sessions

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"time"

	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	taisession "github.com/yaoapp/tai-golang/session"
	taiwstypes "github.com/yaoapp/tai-golang/types"
	"github.com/yaoapp/yao/modules/session"
)

var sessionUpgrader = websocket.Upgrader{CheckOrigin: func(r *http.Request) bool { return true }}

type sessionWS struct {
	conn *websocket.Conn
	mu   sync.Mutex
}

func (w *sessionWS) write(v any) error {
	w.mu.Lock()
	defer w.mu.Unlock()
	_ = w.conn.SetWriteDeadline(time.Now().Add(30 * time.Second))
	return w.conn.WriteJSON(v)
}

// AttachStreams registers ctrl/data WebSocket routes.
func AttachStreams(group *gin.RouterGroup, guard gin.HandlerFunc, service *session.Service, resolvers ...RealtimeProviderResolver) {
	h := &streamHandler{service: service, ctrl: map[string]bool{}, data: map[string]bool{}, realtimeText: map[string]string{}, realtimeEmotion: map[string]any{}}
	if len(resolvers) > 0 {
		h.realtimeResolver = resolvers[0]
	}
	group.GET("/:session_id/ctrl", guard, h.Control)
	group.GET("/:session_id/data", guard, h.Data)
	group.GET("/:session_id/audio", guard, h.Audio)
	group.GET("/:session_id/render", guard, h.Render)
	group.GET("/:session_id/motion", guard, h.Motion)
}

// RealtimeProviderResolver injects server-side LLM credentials into a
// CUI realtime request.
type RealtimeProviderResolver func(context.Context, session.Principal, map[string]any) error

type streamHandler struct {
	service          *session.Service
	realtimeResolver RealtimeProviderResolver
	mu               sync.Mutex
	ctrl             map[string]bool
	data             map[string]bool
	realtimeMu       sync.Mutex
	realtimeText     map[string]string
	realtimeEmotion  map[string]any
}

func (h *streamHandler) live(c *gin.Context) (session.LiveSession, taiwstypes.Session, bool) {
	p, ok := principalOf(c)
	if !ok {
		return nil, nil, false
	}
	if _, err := h.service.Get(c.Request.Context(), p, c.Param("session_id")); err != nil {
		writeError(c, err)
		return nil, nil, false
	}
	live, ok := h.service.Live(c.Param("session_id"))
	if !ok {
		writeError(c, session.ErrRuntimeUnavailable)
		return nil, nil, false
	}
	full, ok := live.(taiwstypes.Session)
	if !ok {
		writeError(c, session.ErrRuntimeUnavailable)
		return nil, nil, false
	}
	return live, full, true
}

func (h *streamHandler) acquire(kind, sessionID string) bool {
	h.mu.Lock()
	defer h.mu.Unlock()
	m := h.ctrl
	if kind == "data" {
		m = h.data
	}
	if m[sessionID] {
		return false
	}
	m[sessionID] = true
	return true
}
func (h *streamHandler) release(kind, sessionID string) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if kind == "data" {
		delete(h.data, sessionID)
		return
	}
	delete(h.ctrl, sessionID)
}

func (h *streamHandler) Control(c *gin.Context) {
	live, full, ok := h.live(c)
	if !ok {
		return
	}
	sessionID := c.Param("session_id")
	if !h.acquire("ctrl", sessionID) {
		writeError(c, fmt.Errorf("%w: ctrl channel is already connected", session.ErrConflict))
		return
	}
	defer h.release("ctrl", sessionID)
	conn, err := sessionUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &sessionWS{conn: conn}
	state := &controlState{}
	for {
		var frame struct {
			Kind string         `json:"kind"`
			Data map[string]any `json:"data"`
		}
		if err := conn.ReadJSON(&frame); err != nil {
			return
		}
		if err := h.handleControl(c, out, state, frame.Kind, frame.Data, live, full); err != nil {
			_ = out.write(map[string]any{"kind": "error", "data": map[string]any{"code": "invalid_request", "message": err.Error()}})
			continue
		}
	}
}

type controlState struct {
	mu        sync.Mutex
	relayDone chan struct{}
	completed bool
}

func (s *controlState) startRelay(done chan struct{}) {
	s.mu.Lock()
	s.relayDone = done
	s.completed = false
	s.mu.Unlock()
}
func (s *controlState) markCompleted() { s.mu.Lock(); s.completed = true; s.mu.Unlock() }
func (s *controlState) takeCompleted() bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	v := s.completed
	s.completed = false
	return v
}
func (s *controlState) takeRelay() chan struct{} {
	s.mu.Lock()
	done := s.relayDone
	s.relayDone = nil
	s.mu.Unlock()
	return done
}

func (h *streamHandler) handleControl(c *gin.Context, out *sessionWS, state *controlState, kind string, data map[string]any, live session.LiveSession, full taiwstypes.Session) error {
	sessionID := c.Param("session_id")
	switch kind {
	case "prompt":
		input := decodeMap(data)
		msg := messageFromMap(input)
		if msg == nil {
			return errors.New("message is required")
		}
		turn, err := h.service.BeginTurn(c.Request.Context(), principalFromContext(c), sessionID, input)
		if err != nil {
			return err
		}
		if err := live.Prompt(msg); err != nil {
			_, _ = h.service.FinishTurn(c.Request.Context(), principalFromContext(c), sessionID, session.TurnStatusFailed, nil, nil, err.Error())
			return err
		}
		return out.write(map[string]any{"kind": "action.accepted", "data": map[string]any{"turn_id": turn.TurnID}})
	case "followup":
		msg := messageFromMap(decodeMap(data))
		if msg == nil {
			return errors.New("message is required")
		}
		_, err := live.Followup(msg)
		return err
	case "steer":
		msg := messageFromMap(decodeMap(data))
		if msg == nil {
			return errors.New("message is required")
		}
		_, err := live.Steer(msg)
		return err
	case "cancel":
		if err := live.Cancel(); err != nil {
			return err
		}
		_, _ = h.service.FinishTurn(c.Request.Context(), principalFromContext(c), sessionID, session.TurnStatusCancelled, nil, nil, "")
		return nil
	case "close":
		_, _ = h.service.FinishTurn(c.Request.Context(), principalFromContext(c), sessionID, session.TurnStatusCancelled, nil, nil, "")
		return live.Close(c.Request.Context())
	case "read":
		limit := intFromAny(data["limit"], 50)
		page, err := h.service.MessagesPage(c.Request.Context(), sessionID, limit, stringFromAny(data["before"]))
		if err != nil {
			return err
		}
		return out.write(map[string]any{"kind": "read_complete", "data": map[string]any{"messages": page.Messages, "has_more": page.HasMore, "next_before": page.NextBefore, "last_seq": page.LastSeq}})
	case "resolve_permission":
		requestID, _ := data["request_id"].(string)
		if requestID == "" {
			return errors.New("request_id is required")
		}
		buf, _ := json.Marshal(data["response"])
		var resp taiwstypes.PermissionResponse
		if err := json.Unmarshal(buf, &resp); err != nil {
			return err
		}
		return full.ResolvePermission(requestID, &resp)
	case "resolve_elicitation":
		id, _ := data["id"].(string)
		if id == "" {
			return errors.New("id is required")
		}
		buf, _ := json.Marshal(data["response"])
		var resp taiwstypes.ElicitationResponse
		if err := json.Unmarshal(buf, &resp); err != nil {
			return err
		}
		return full.ResolveElicitation(id, &resp)
	case "update_session":
		req := session.UpdateRequest{}
		buf, _ := json.Marshal(data)
		if err := json.Unmarshal(buf, &req); err != nil {
			return err
		}
		_, err := h.service.Update(c.Request.Context(), principalFromContext(c), sessionID, req)
		return err
	case "set_config_option":
		configID, _ := data["configId"].(string)
		if configID == "" {
			configID, _ = data["config_id"].(string)
		}
		if configID == "" {
			return errors.New("configId is required")
		}
		buf, _ := json.Marshal(data["value"])
		var value taiwstypes.ConfigOptionValue
		if err := json.Unmarshal(buf, &value); err != nil {
			return err
		}
		return full.SetConfigOption(configID, &value)
	case "update_queue":
		buf, _ := json.Marshal(data)
		var action taiwstypes.QueueAction
		if err := json.Unmarshal(buf, &action); err != nil {
			return err
		}
		return full.UpdateQueue(&action)
	case "start_realtime":
		if prev := state.takeRelay(); prev != nil {
			select {
			case <-prev:
			case <-time.After(5 * time.Second):
				return errors.New("previous realtime cleanup timed out")
			}
		}
		if h.realtimeResolver != nil {
			if err := h.realtimeResolver(c.Request.Context(), principalFromContext(c), data); err != nil {
				return err
			}
		}
		req, err := realtimeRequest(data)
		if err != nil {
			return err
		}
		if _, err := h.service.StartRealtime(c.Request.Context(), principalFromContext(c), sessionID, data); err != nil {
			return err
		}
		// StartRealtime is blocking and owns RecvAction until realtime.started.
		if err := full.StartRealtime(req); err != nil {
			_ = h.service.CompleteRealtime(context.WithoutCancel(c.Request.Context()), sessionID, session.RealtimeError, "", nil, nil, map[string]any{"error": err.Error()})
			return err
		}
		// StartRealtime consumes the action; Tai-golang exposes the parsed
		// payload through RealtimeStartedReporter.
		startedData := map[string]any{}
		var capabilities map[string]any
		var metadata = map[string]any{"source": "sdk-start"}
		if reporter, ok := full.(taisession.RealtimeStartedReporter); ok {
			if started, ok := reporter.LastRealtimeStarted(); ok && started != nil {
				if len(started.Capabilities) > 0 {
					_ = json.Unmarshal(started.Capabilities, &capabilities)
				}
				startedData["capabilities"] = capabilities
				startedData["audio_channel_id"] = started.AudioChannelID
				startedData["motion_channel_id"] = started.MotionChannelID
				metadata["audio_channel_id"] = started.AudioChannelID
				metadata["motion_channel_id"] = started.MotionChannelID
			}
		}
		_ = h.service.ActivateRealtime(context.WithoutCancel(c.Request.Context()), sessionID, capabilities, metadata)
		if err := out.write(map[string]any{"kind": "realtime.started", "data": startedData}); err != nil {
			return err
		}
		done := make(chan struct{})
		state.startRelay(done)
		go h.relayCtrlEvents(c, out, full, done, state)
		return nil
	case "stop_realtime":
		if err := full.StopRealtime(); err != nil {
			return err
		}
		done := state.takeRelay()
		if done != nil {
			select {
			case <-done:
			case <-time.After(5 * time.Second):
			case <-c.Request.Context().Done():
				return nil
			}
		}
		if !state.takeCompleted() {
			_ = h.service.CompleteRealtime(context.WithoutCancel(c.Request.Context()), sessionID, session.RealtimeStopped, "", nil, nil, nil)
		}
		return out.write(map[string]any{"kind": "realtime.stopped", "data": map[string]any{}})
	case "update_realtime":
		buf, _ := json.Marshal(data)
		var opts taiwstypes.RealtimeUpdateOptions
		if err := json.Unmarshal(buf, &opts); err != nil {
			return err
		}
		return full.UpdateRealtime(&opts)
	case "audio_commit":
		return full.AudioCommit()
	case "audio_clear":
		return full.AudioClear()
	case "audio_interrupt":
		return full.AudioInterrupt()
	case "response_create":
		return full.ResponseCreate()
	default:
		return errors.New("unsupported control kind: " + kind)
	}
}

// relayCtrlEvents forwards Tai ctrl/action events (including realtime.*,
// permission and elicitation requests) to the CUI ctrl WebSocket.
func (h *streamHandler) relayCtrlEvents(c *gin.Context, out *sessionWS, full taiwstypes.Session, done chan struct{}, state *controlState) {
	defer close(done)
	for {
		msg, err := full.RecvAction()
		if err != nil {
			return
		}
		if len(msg.Data) > 0 {
			var data map[string]any
			if json.Unmarshal(msg.Data, &data) == nil {
				h.persistRealtimeEvent(c, msg.Kind, data)
			}
		}
		if err := out.write(map[string]any{"kind": msg.Kind, "data": json.RawMessage(msg.Data)}); err != nil {
			return
		}
		if msg.Kind == "realtime.stopped" {
			state.markCompleted()
			return
		}
	}
}

func (h *streamHandler) persistRealtimeEvent(c *gin.Context, kind string, data map[string]any) {
	sessionID := c.Param("session_id")
	ctx := context.WithoutCancel(c.Request.Context())
	switch kind {
	case "realtime.started":
		capabilities, _ := data["capabilities"].(map[string]any)
		metadata := map[string]any{}
		for _, key := range []string{"audio_channel_id", "motion_channel_id"} {
			if value, ok := data[key]; ok {
				metadata[key] = value
			}
		}
		_ = h.service.ActivateRealtime(ctx, sessionID, capabilities, metadata)
	case "realtime.updated":
		_ = h.service.ActivateRealtime(ctx, sessionID, nil, map[string]any{"realtime_updated": data})
	case "realtime.stopped":
		transcript, emotion := h.takeRealtimeTranscript(sessionID)
		_ = h.service.CompleteRealtime(ctx, sessionID, session.RealtimeStopped, transcript, emotion, nil, nil)
	case "realtime.error":
		transcript, emotion := h.takeRealtimeTranscript(sessionID)
		_ = h.service.CompleteRealtime(ctx, sessionID, session.RealtimeError, transcript, emotion, nil, data)
	case "realtime.task_start", "realtime.task_end", "realtime.task_cancel":
		taskID, _ := data["task_id"].(string)
		if taskID == "" {
			return
		}
		status := "running"
		if kind == "realtime.task_end" {
			status, _ = data["status"].(string)
			if status == "" {
				status = "complete"
			}
		}
		if kind == "realtime.task_cancel" {
			status = "cancelled"
		}
		now := h.service.Now()
		task := session.RealtimeTask{TaskID: taskID, SessionID: sessionID, Status: status, Source: stringFromAny(data["source"]), Instruction: stringFromAny(data["instruction"]), Reason: stringFromAny(data["reason"]), Metadata: data}
		if kind == "realtime.task_start" {
			task.StartedAt = &now
		}
		if kind != "realtime.task_start" {
			task.EndedAt = &now
		}
		_ = h.service.UpsertRealtimeTask(ctx, principalFromContext(c), sessionID, task)
	}
}

func (h *streamHandler) takeRealtimeTranscript(sessionID string) (string, map[string]any) {
	h.realtimeMu.Lock()
	defer h.realtimeMu.Unlock()
	text := h.realtimeText[sessionID]
	delete(h.realtimeText, sessionID)
	emotion, _ := h.realtimeEmotion[sessionID].(map[string]any)
	delete(h.realtimeEmotion, sessionID)
	return text, emotion
}

func (h *streamHandler) recordRenderEvent(sessionID string, event taiwstypes.RenderEvent) {
	h.realtimeMu.Lock()
	defer h.realtimeMu.Unlock()
	if h.realtimeText == nil {
		h.realtimeText = map[string]string{}
	}
	if h.realtimeEmotion == nil {
		h.realtimeEmotion = map[string]any{}
	}
	switch event.Type {
	case "transcript.delta":
		h.realtimeText[sessionID] += event.Content
	case "transcript.done", "input_transcript.done":
		if event.Transcript != "" {
			h.realtimeText[sessionID] = event.Transcript
		}
	case "emotion":
		h.realtimeEmotion[sessionID] = map[string]any{"state": event.State, "emotion": event.Emotion, "intensity": event.Intensity}
	}
}

func (h *streamHandler) Data(c *gin.Context) {
	_, full, ok := h.live(c)
	if !ok {
		return
	}
	sessionID := c.Param("session_id")
	if !h.acquire("data", sessionID) {
		writeError(c, fmt.Errorf("%w: data channel is already connected", session.ErrConflict))
		return
	}
	defer h.release("data", sessionID)
	conn, err := sessionUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &sessionWS{conn: conn}
	var output map[string]any
	for {
		msg, err := full.RecvEvent()
		if err != nil {
			_ = h.finishActive(c, session.TurnStatusFailed, err.Error(), nil)
			return
		}
		data := map[string]any{}
		if len(msg.Data) > 0 {
			_ = json.Unmarshal(msg.Data, &data)
		}
		event := session.Event{Seq: msg.Seq, Kind: msg.Kind, Data: data}
		if msg.Kind == "agent_message" || msg.Kind == "agent_message_chunk" {
			output = data
		}
		_ = h.service.AppendEvent(c.Param("session_id"), event)
		if msg.Kind == "session_info_update" {
			if title, ok := data["title"].(string); ok && strings.TrimSpace(title) != "" {
				_ = h.service.UpdateTitle(context.WithoutCancel(c.Request.Context()), c.Param("session_id"), title)
			}
		}
		// Persist the terminal turn before emitting the idle state to CUI.
		// A client that observes idle must be able to read the turn history.
		if msg.Kind == "state_update" {
			if status, ok := terminalTurnStatus(data); ok {
				if err := h.finishActive(c, status, stringFromAny(data["error"]), output); err != nil {
					return
				}
			}
		}
		if err := out.write(map[string]any{"seq": msg.Seq, "kind": msg.Kind, "data": data}); err != nil {
			return
		}
	}
}

func (h *streamHandler) finishActive(c *gin.Context, status, errText string, output map[string]any) error {
	turn := h.service.ActiveTurn(c.Param("session_id"))
	if turn == nil {
		return nil
	}
	_, err := h.service.FinishTurn(c.Request.Context(), principalFromContext(c), c.Param("session_id"), status, output, nil, errText)
	return err
}

func terminalTurnStatus(data map[string]any) (string, bool) {
	state := strings.ToLower(stringFromAny(data["state"]))
	if state != "idle" && state != "requires_action" {
		return "", false
	}
	if state == "requires_action" {
		return "", false
	}
	reason := strings.ToLower(stringFromAny(data["stopReason"]))
	switch reason {
	case "cancelled":
		return session.TurnStatusCancelled, true
	case "error":
		return session.TurnStatusFailed, true
	default:
		return session.TurnStatusCompleted, true
	}
}

func principalFromContext(c *gin.Context) session.Principal {
	p, _ := principalOf(c)
	return p
}

func decodeMap(data map[string]any) map[string]any {
	if data == nil {
		return map[string]any{}
	}
	return data
}

func messageFromMap(data map[string]any) *taiwstypes.UserMessage {
	if data == nil {
		return nil
	}
	msg := &taiwstypes.UserMessage{}
	if id, ok := data["id"].(string); ok {
		msg.ID = id
	}
	if text, ok := data["message"].(string); ok {
		msg.Message = text
	}
	if raw, ok := data["content"]; ok {
		buf, _ := json.Marshal(raw)
		_ = json.Unmarshal(buf, &msg.Content)
	}
	if raw, ok := data["attachments"]; ok {
		buf, _ := json.Marshal(raw)
		_ = json.Unmarshal(buf, &msg.Attachments)
	}
	if msg.Message == "" && len(msg.Content) == 0 {
		return nil
	}
	return msg
}

func realtimeRequest(data map[string]any) (*taiwstypes.RealtimeRequest, error) {
	buf, err := json.Marshal(data)
	if err != nil {
		return nil, err
	}
	var req taiwstypes.RealtimeRequest
	if err := json.Unmarshal(buf, &req); err != nil {
		return nil, err
	}
	return &req, nil
}

func stringFromAny(value any) string {
	if s, ok := value.(string); ok {
		return s
	}
	return ""
}
func intFromAny(value any, fallback int) int {
	if n, ok := value.(float64); ok {
		return int(n)
	}
	if n, ok := value.(int); ok {
		return n
	}
	return fallback
}

func (h *streamHandler) Audio(c *gin.Context) {
	_, full, ok := h.live(c)
	if !ok {
		return
	}
	conn, err := sessionUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &sessionWS{conn: conn}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			_, data, err := conn.ReadMessage()
			if err != nil {
				return
			}
			if err := full.AudioAppend(data); err != nil {
				return
			}
		}
	}()
	for {
		select {
		case frame, ok := <-full.RecvAudio():
			if !ok {
				return
			}
			out.mu.Lock()
			_ = conn.WriteMessage(websocket.BinaryMessage, frame.Data)
			out.mu.Unlock()
		case <-done:
			return
		case <-c.Request.Context().Done():
			return
		}
	}
}

func (h *streamHandler) Render(c *gin.Context) {
	_, full, ok := h.live(c)
	if !ok {
		return
	}
	conn, err := sessionUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &sessionWS{conn: conn}
	for {
		select {
		case event, ok := <-full.RecvRender():
			if !ok {
				return
			}
			h.recordRenderEvent(c.Param("session_id"), *event)
			if err := out.write(event); err != nil {
				return
			}
		case <-c.Request.Context().Done():
			return
		}
	}
}

func (h *streamHandler) Motion(c *gin.Context) {
	_, full, ok := h.live(c)
	if !ok {
		return
	}
	conn, err := sessionUpgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return
	}
	defer conn.Close()
	out := &sessionWS{conn: conn}
	for {
		select {
		case frame, ok := <-full.RecvMotion():
			if !ok {
				return
			}
			if err := out.write(frame); err != nil {
				return
			}
		case <-c.Request.Context().Done():
			return
		}
	}
}
