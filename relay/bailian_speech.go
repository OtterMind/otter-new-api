package relay

import (
	"bytes"
	"context"
	"errors"
	"math"
	"net/http"
	"net/url"
	"regexp"
	"slices"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/QuantumNous/new-api/common"
	"github.com/QuantumNous/new-api/dto"
	"github.com/QuantumNous/new-api/pkg/jsplugin"
	"github.com/QuantumNous/new-api/relay/channel"
	relaycommon "github.com/QuantumNous/new-api/relay/common"
	relayconstant "github.com/QuantumNous/new-api/relay/constant"
	"github.com/QuantumNous/new-api/relay/requestplugin"
	"github.com/QuantumNous/new-api/service"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
)

const (
	BailianSpeechPath   = "/api-ws/v1/inference"
	bailianSpeechModel  = "qwen-audio-3.1-tts-flash"
	bailianSpeechPlugin = "bailian-tts"
)

// PinBailianSpeech binds the only supported model before distribution. The
// run-task frame cannot change what the API token and the wallet authorized.
func PinBailianSpeech(c *gin.Context) {
	if !websocket.IsWebSocketUpgrade(c.Request) || c.Request.ContentLength != 0 {
		c.AbortWithStatus(http.StatusBadRequest)
		return
	}
	if origins := c.Request.Header.Values("Origin"); len(origins) > 1 || (len(origins) == 1 && !strings.EqualFold(origins[0], "https://"+c.Request.Host)) {
		c.AbortWithStatus(http.StatusForbidden)
		return
	}
	generation := jsplugin.DefaultRegistry.Generation()
	plugin, ok := generation.Get(bailianSpeechPlugin)
	if !ok || !slices.Contains(plugin.Meta.Models, bailianSpeechModel) {
		c.AbortWithStatus(http.StatusNotFound)
		return
	}
	c.Set(jsplugin.ContextKeyPinnedPlugin, jsplugin.PinnedPlugin{Generation: generation, Plugin: plugin})
	c.Set("resolved_task_model", bailianSpeechModel)
	c.Set("expected_task_plugin_key", bailianSpeechPlugin)
	c.Set("task_plugin_key", bailianSpeechPlugin)
	c.Set("platform", bailianSpeechPlugin)
	c.Set("task_action", "speech_websocket")
	c.Set("relay_mode", relayconstant.RelayModeVideoSubmit)
}

type speechCommand struct {
	Header struct {
		Action    string `json:"action"`
		ID        string `json:"task_id"`
		Streaming string `json:"streaming"`
	} `json:"header"`
	Payload struct {
		Group      string         `json:"task_group,omitempty"`
		Task       string         `json:"task,omitempty"`
		Function   string         `json:"function,omitempty"`
		Model      string         `json:"model,omitempty"`
		Parameters map[string]any `json:"parameters,omitempty"`
		Input      struct {
			Text string `json:"text,omitempty"`
		} `json:"input"`
	} `json:"payload"`
}

var speechID = regexp.MustCompile("^[a-fA-F0-9]{8}-?[a-fA-F0-9]{4}-?[a-fA-F0-9]{4}-?[a-fA-F0-9]{4}-?[a-fA-F0-9]{12}$")

type speechSession struct {
	id                 string
	started, finishing bool
	chars              int
	audio              bool
	usage              *speechUsage
}

// Re-encode the validated envelope so duplicate fields or extra top-level
// parameters cannot select another model or another task upstream.
func (s *speechSession) command(data []byte) ([]byte, error) {
	var cmd speechCommand
	invalid := errors.New("invalid speech command")
	if common.Unmarshal(data, &cmd) != nil || cmd.Header.Streaming != "duplex" || s.finishing {
		return nil, invalid
	}
	h, p := cmd.Header, cmd.Payload
	if s.id == "" {
		voice, _ := p.Parameters["voice"].(string)
		if !speechID.MatchString(h.ID) {
			return nil, invalid
		}
		s.id = h.ID
		if h.Action != "run-task" || p.Group != "audio" || p.Task != "tts" || p.Function != "SpeechSynthesizer" ||
			p.Model != bailianSpeechModel || strings.TrimSpace(voice) == "" || p.Input.Text != "" {
			return nil, invalid
		}
		if fix, ok := p.Parameters["hot_fix"].(map[string]any); ok && fix["replace"] != nil {
			return nil, invalid
		}
	} else {
		if h.ID != s.id || !s.started || p.Model != "" || p.Group != "" || p.Task != "" || p.Function != "" || p.Parameters != nil {
			return nil, invalid
		}
		switch h.Action {
		case "continue-task":
			size := utf8.RuneCountInString(p.Input.Text)
			if size == 0 || size > 20_000 || s.chars+size > 200_000 {
				return nil, invalid
			}
			s.chars += size
		case "finish-task":
			if p.Input.Text != "" || s.chars == 0 {
				return nil, invalid
			}
			s.finishing = true
		default:
			return nil, invalid
		}
	}
	return common.Marshal(cmd)
}

type speechUsage struct {
	Input  int64 `json:"input_tokens"`
	Output int64 `json:"output_tokens"`
	Total  int64 `json:"total_tokens"`
}

type speechEvent struct {
	Header struct {
		ID    string `json:"task_id"`
		Event string `json:"event"`
	} `json:"header"`
	Payload struct {
		Usage *speechUsage `json:"usage"`
	} `json:"payload"`
}

func (s *speechSession) event(data []byte) (string, error) {
	var e speechEvent
	if common.Unmarshal(data, &e) != nil || s.id == "" || e.Header.ID != s.id {
		return "", errors.New("invalid speech event")
	}
	switch e.Header.Event {
	case "task-started":
		s.started = true
	case "result-generated", "task-finished", "task-failed":
	default:
		return "", errors.New("unknown speech event")
	}
	// Receipts are cumulative. Keep the last complete one across disconnects.
	if u := e.Payload.Usage; u != nil && u.Input > 0 && u.Output > 0 && u.Input <= math.MaxInt32 && u.Output <= math.MaxInt32 && (u.Total == 0 || u.Total == u.Input+u.Output) {
		if s.usage != nil && (u.Input < s.usage.Input || u.Output < s.usage.Output) {
			return "", errors.New("decreasing speech usage")
		}
		s.usage = u
	}
	return e.Header.Event, nil
}

type speechFrame struct {
	kind int
	data []byte
	err  error
}

func readSpeechFrames(ctx context.Context, conn *websocket.Conn) <-chan speechFrame {
	frames := make(chan speechFrame)
	go func() {
		for {
			kind, data, err := conn.ReadMessage()
			select {
			case frames <- speechFrame{kind, data, err}:
			case <-ctx.Done():
				return
			}
			if err != nil {
				return
			}
		}
	}()
	return frames
}

func writeSpeechFrame(conn *websocket.Conn, kind int, data []byte) error {
	if err := conn.SetWriteDeadline(time.Now().Add(10 * time.Second)); err != nil {
		return err
	}
	return conn.WriteMessage(kind, data)
}

func (s *speechSession) relay(c *gin.Context, info *relaycommon.RelayInfo, client, upstream *websocket.Conn) error {
	ctx, cancel := context.WithTimeout(c.Request.Context(), 10*time.Minute)
	defer cancel()
	client.SetReadLimit(256 << 10)
	upstream.SetReadLimit(1 << 20)
	inbound := readSpeechFrames(ctx, client)
	events := readSpeechFrames(ctx, upstream)
	idle := time.NewTimer(23 * time.Second)
	defer idle.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-idle.C:
			return errors.New("speech session timed out")
		case frame := <-inbound:
			if frame.err != nil {
				inbound = nil
				if s.chars == 0 {
					return frame.err
				}
				if s.finishing {
					continue
				}
				// Finish accepted text even when the caller went away before finish-task.
				frame.kind = websocket.TextMessage
				frame.data, _ = common.Marshal(gin.H{"header": gin.H{"action": "finish-task", "task_id": s.id, "streaming": "duplex"}, "payload": gin.H{"input": gin.H{}}})
			}
			if s.finishing {
				// No further command can change a submitted task. Drain the receipt.
				continue
			}
			if frame.kind != websocket.TextMessage {
				return errors.New("expected speech command")
			}
			payload, err := s.command(frame.data)
			if err != nil {
				return err
			}
			if _, apiErr := requestplugin.TaskEgress(c, info, bytes.NewReader(payload)); apiErr != nil {
				return errors.New("speech command rejected")
			}
			if err = writeSpeechFrame(upstream, websocket.TextMessage, payload); err != nil {
				return err
			}
			idle.Reset(40 * time.Second)
		case frame := <-events:
			if frame.err != nil {
				return frame.err
			}
			event := ""
			if frame.kind == websocket.BinaryMessage {
				s.audio = s.audio || len(frame.data) > 0
			} else {
				var err error
				event, err = s.event(frame.data)
				if err != nil {
					return err
				}
				if event == "task-failed" {
					return errors.New("speech synthesis failed")
				}
			}
			if inbound != nil {
				if err := writeSpeechFrame(client, frame.kind, frame.data); err != nil {
					// Never abandon the receipt just because the downstream write failed.
					_ = client.Close()
				}
			}
			if event == "task-finished" {
				return nil
			}
			idle.Reset(40 * time.Second)
		}
	}
}

func submitBailianSpeech(c *gin.Context, info *relaycommon.RelayInfo) (*channel.TaskSubmitResponse, *dto.TaskError) {
	target, err := url.Parse(info.ChannelBaseUrl)
	if err != nil || target.Scheme != "https" || !strings.HasSuffix(target.Hostname(), ".maas.aliyuncs.com") ||
		target.User != nil || target.Port() != "" || target.RawQuery != "" || target.Fragment != "" || strings.Trim(target.Path, "/") != "" {
		return nil, service.TaskErrorWrapperLocal(errors.New("invalid Bailian workspace URL"), "invalid_channel", http.StatusBadRequest)
	}
	target.Scheme, target.Path = "wss", BailianSpeechPath
	dialer := websocket.Dialer{HandshakeTimeout: 10 * time.Second}
	if info.ChannelSetting.Proxy != "" {
		proxyURL, _, proxyErr := common.ParseProxyURLRuntime(info.ChannelSetting.Proxy)
		if proxyErr != nil {
			return nil, service.TaskErrorWrapperLocal(errors.New("invalid channel proxy"), "invalid_channel", http.StatusBadRequest)
		}
		dialer.Proxy = http.ProxyURL(proxyURL)
	}
	upstream, resp, err := dialer.DialContext(c.Request.Context(), target.String(), http.Header{"Authorization": {"Bearer " + info.ApiKey}})
	if err != nil {
		if resp != nil {
			resp.Body.Close()
		}
		return nil, service.TaskErrorWrapperLocal(errors.New("speech upstream unavailable"), "speech_unavailable", http.StatusBadGateway)
	}
	defer upstream.Close()
	defer func() {
		_ = upstream.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	}()
	// After upgrading, return a terminal task even on error. Retrying a live
	// session or losing the receipt on client cancellation would misbill it.
	result := &channel.TaskSubmitResponse{UpstreamTaskID: info.PublicTaskID, TaskData: []byte("{}"), Immediate: relaycommon.FailTaskInfo("Speech synthesis failed")}
	upgrader := websocket.Upgrader{HandshakeTimeout: 10 * time.Second}
	client, err := upgrader.Upgrade(c.Writer, c.Request, nil)
	if err != nil {
		return result, nil
	}
	defer client.Close()
	c.Request = c.Request.WithContext(context.WithoutCancel(c.Request.Context()))
	info.IsStream = true
	var session speechSession
	if err = session.relay(c, info, client, upstream); err != nil {
		failure, _ := common.Marshal(gin.H{"header": gin.H{"event": "task-failed", "task_id": session.id, "error_code": "SpeechTaskFailed", "error_message": "Speech session failed"}, "payload": gin.H{}})
		_ = writeSpeechFrame(client, websocket.TextMessage, failure)
	}
	_ = client.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(websocket.CloseNormalClosure, ""), time.Now().Add(time.Second))
	if session.usage != nil || session.audio {
		result.Immediate = &relaycommon.TaskInfo{Status: "SUCCESS", Progress: "100%"}
		if u := session.usage; u != nil {
			result.Immediate.UsageFacts = map[string]any{"input_tokens": float64(u.Input), "output_tokens": float64(u.Output)}
		}
		result.TaskData, _ = common.Marshal(gin.H{"usage": session.usage})
	}
	return result, nil
}
