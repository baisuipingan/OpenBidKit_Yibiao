package agent

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"testing"
)

func TestCreateSessionSendsTextProfileParameters(t *testing.T) {
	var received []map[string]any
	sidecar := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/sessions" {
			t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
		}
		var request struct {
			ModelConfig map[string]any `json:"modelConfig"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		received = append(received, request.ModelConfig)
		_, _ = w.Write([]byte(`{"ok":true,"data":{"sessionId":"fixture"}}`))
	}))
	defer sidecar.Close()

	client := NewClient(sidecar.URL, "fixture")
	configured := ModelConfig{
		ContextLengthLimit: 100000, OutputTokenLimit: 3210, ReasoningEffort: "high",
		Temperature: new(0.0), RequestMode: "normal", ConcurrencyLimit: 4,
	}
	for _, model := range []ModelConfig{configured, {ContextLengthLimit: 100000}} {
		if _, err := client.CreateSession(t.Context(), CreateSessionRequest{ModelConfig: model}); err != nil {
			t.Fatal(err)
		}
	}
	if got := received[0]; len(got) != 5 || got["contextLengthLimit"] != 100000.0 ||
		got["outputTokenLimit"] != 3210.0 || got["reasoningEffort"] != "high" || got["requestMode"] != "normal" || got["temperature"] != 0.0 {
		t.Fatalf("unexpected configured request: %v", got)
	}
	if got := received[1]; len(got) != 1 || got["contextLengthLimit"] != 100000.0 {
		t.Fatalf("unexpected legacy request: %v", got)
	}
}
