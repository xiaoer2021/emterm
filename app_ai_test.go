package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"emterm/internal/store"
)

func TestAiChatWithOpenAICompatibleServer(t *testing.T) {
	dir := t.TempDir()
	t.Setenv("APPDATA", dir)

	var gotAuth, gotModel, gotUser string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/v1/models") {
			w.Header().Set("Content-Type", "application/json")
			_ = json.NewEncoder(w).Encode(map[string]any{"data": []any{
				map[string]string{"id": "test-model"},
				map[string]string{"id": "other-model"},
			}})
			return
		}
		if !strings.HasSuffix(r.URL.Path, "/v1/chat/completions") {
			t.Errorf("unexpected path: %s", r.URL.Path)
		}
		gotAuth = r.Header.Get("Authorization")
		var req aiChatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		gotModel = req.Model
		if len(req.Messages) == 2 {
			gotUser = req.Messages[1].Content
		}
		w.Header().Set("Content-Type", "application/json")
		body := map[string]any{"choices": []any{map[string]any{
			"message": map[string]string{"role": "assistant", "content": "```bash\ndf -h\n```"},
		}}}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer srv.Close()

	st, err := store.Open()
	if err != nil {
		t.Fatalf("open store: %v", err)
	}
	s := st.Settings()
	s.AIEndpoint = srv.URL + "/v1"
	s.AIModel = "test-model"
	s.AIKey = "secret"
	if err := st.SaveSettings(s); err != nil {
		t.Fatalf("save settings: %v", err)
	}

	app := &App{store: st}
	reply, err := app.AiChat("看下磁盘", "远程当前目录：/opt")
	if err != nil {
		t.Fatalf("AiChat: %v", err)
	}
	if !strings.Contains(reply, "df -h") {
		t.Fatalf("unexpected reply: %q", reply)
	}
	if gotAuth != "Bearer secret" {
		t.Fatalf("unexpected Authorization: %q", gotAuth)
	}
	if gotModel != "test-model" {
		t.Fatalf("unexpected model: %q", gotModel)
	}
	if !strings.Contains(gotUser, "远程当前目录：/opt") || !strings.Contains(gotUser, "看下磁盘") {
		t.Fatalf("context/prompt missing: %q", gotUser)
	}
	if _, err := app.AiTest(); err != nil {
		t.Fatalf("AiTest: %v", err)
	}
	models, err := app.AiModels(srv.URL+"/v1", "secret")
	if err != nil {
		t.Fatalf("AiModels: %v", err)
	}
	if len(models) != 2 || models[0] != "test-model" {
		t.Fatalf("unexpected models: %v", models)
	}
}

func TestChatEndpointNormalization(t *testing.T) {
	cases := map[string]string{
		"":                           "",
		"http://127.0.0.1:11434":     "http://127.0.0.1:11434/v1/chat/completions",
		"https://api.example.com/v1": "https://api.example.com/v1/chat/completions",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/chat/completions",
	}
	for in, want := range cases {
		if got := chatEndpoint(in); got != want {
			t.Errorf("chatEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
	modelCases := map[string]string{
		"http://127.0.0.1:11434":                      "http://127.0.0.1:11434/v1/models",
		"https://api.example.com/v1":                  "https://api.example.com/v1/models",
		"https://api.example.com/v1/chat/completions": "https://api.example.com/v1/models",
	}
	for in, want := range modelCases {
		if got := modelsEndpoint(in); got != want {
			t.Errorf("modelsEndpoint(%q) = %q, want %q", in, got, want)
		}
	}
}
