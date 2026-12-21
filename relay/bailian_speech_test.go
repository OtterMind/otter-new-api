package relay

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/QuantumNous/new-api/common"
	"github.com/gin-gonic/gin"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestBailianSpeechCommands(t *testing.T) {
	const id = "a39861ca-2fd0-4d6e-a75c-79aa66a5c2d6"
	const run = `{"header":{"action":"run-task","task_id":"` + id + `","streaming":"duplex"},"payload":{"task_group":"audio","task":"tts","function":"SpeechSynthesizer","model":"qwen-audio-3.1-tts-flash","parameters":{"voice":"fixture","volume":0},"input":{}}}`
	const text = `{"header":{"action":"continue-task","task_id":"` + id + `","streaming":"duplex"},"payload":{"input":{"text":"Hello"}}}`
	const finish = `{"header":{"action":"finish-task","task_id":"` + id + `","streaming":"duplex"},"payload":{"input":{}}}`
	for _, input := range []string{text, finish, strings.Replace(run, "tts-flash", "tts-plus", 1), strings.Replace(run, "audio", "video", 1), strings.Replace(run, id, "wrong", 1)} {
		var s speechSession
		_, err := s.command([]byte(input))
		require.Error(t, err)
	}
	var s speechSession
	body, err := s.command([]byte(run))
	require.NoError(t, err)
	assert.JSONEq(t, run, string(body))
	_, err = s.command([]byte(text))
	require.Error(t, err)
	_, err = s.event([]byte(`{"header":{"task_id":"` + id + `","event":"task-started"}}`))
	require.NoError(t, err)
	for _, bad := range []string{run, finish, strings.Replace(text, id, "other", 1), strings.Replace(text, "Hello", strings.Repeat("a", 20001), 1)} {
		_, err = s.command([]byte(bad))
		require.Error(t, err)
	}
	for _, input := range []string{text, text, finish} {
		_, err = s.command([]byte(input))
		require.NoError(t, err)
	}
	_, err = s.command([]byte(text))
	require.Error(t, err)
}

func TestBailianSpeechFinalReceipt(t *testing.T) {
	s := speechSession{id: "task", started: true}
	for _, tc := range []struct {
		event   string
		in, out int64
		invalid bool
	}{
		{"result-generated", 0, 0, false},
		{"result-generated", 4, 8, false},
		{"result-generated", 2, 4, true},
		{"task-finished", 12, 32, false},
	} {
		frame, err := common.Marshal(gin.H{"header": gin.H{"task_id": "task", "event": tc.event}, "payload": gin.H{"usage": gin.H{"input_tokens": tc.in, "output_tokens": tc.out}}})
		require.NoError(t, err)
		_, err = s.event(frame)
		if tc.invalid {
			require.Error(t, err)
		} else {
			require.NoError(t, err)
		}
	}
	assert.Equal(t, &speechUsage{Input: 12, Output: 32}, s.usage)
	_, err := s.event([]byte(`{"header":{"event":"task-finished","task_id":"another"}}`))
	require.Error(t, err)
}

func TestBailianSpeechRejectsCrossOriginAndNonUpgrade(t *testing.T) {
	engine := gin.New()
	engine.GET(BailianSpeechPath, PinBailianSpeech)
	for _, upgrade := range []bool{false, true} {
		w := httptest.NewRecorder()
		r := httptest.NewRequest(http.MethodGet, BailianSpeechPath, nil)
		want := http.StatusBadRequest
		if upgrade {
			r.Header.Set("Connection", "Upgrade")
			r.Header.Set("Upgrade", "websocket")
			r.Header.Set("Origin", "https://other.example")
			want = http.StatusForbidden
		}
		engine.ServeHTTP(w, r)
		assert.Equal(t, want, w.Code)
	}
}
