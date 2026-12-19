package appserver

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"testing/fstest"

	"faster-whisper-gui/internal/config"
	"faster-whisper-gui/internal/proofread"
	"faster-whisper-gui/internal/settings"
)

func TestRequireLoopbackAddr(t *testing.T) {
	for _, ok := range []string{"127.0.0.1:8080", "localhost:8080", "[::1]:8080", "127.0.0.2:1"} {
		if err := requireLoopbackAddr(ok); err != nil {
			t.Errorf("requireLoopbackAddr(%q) = %v, want nil", ok, err)
		}
	}
	for _, bad := range []string{"0.0.0.0:8080", ":8080", "192.168.1.5:8080", "example.com:80", "nonsense"} {
		if err := requireLoopbackAddr(bad); err == nil {
			t.Errorf("requireLoopbackAddr(%q) = nil, want error", bad)
		}
	}
}

func TestSpaHandlerFallback(t *testing.T) {
	h := spaHandler(fstest.MapFS{
		"index.html":    {Data: []byte("<html>app</html>")},
		"assets/app.js": {Data: []byte("js")},
	}, "tok")
	for path, want := range map[string]int{
		"/":               200,
		"/assets/app.js":  200,
		"/some/route":     200, // extension-less: SPA fallback
		"/assets/gone.js": 404, // missing asset must not return index.html
	} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if rr.Code != want {
			t.Errorf("GET %s = %d, want %d", path, rr.Code, want)
		}
	}
}

func TestIndexGetsAPIToken(t *testing.T) {
	h := spaHandler(fstest.MapFS{
		"index.html": {Data: []byte(`<meta name="api-token" content="__API_TOKEN__">`)},
	}, "abc123")
	for _, path := range []string{"/", "/index.html", "/some/route"} {
		rr := httptest.NewRecorder()
		h.ServeHTTP(rr, httptest.NewRequest("GET", path, nil))
		if got := rr.Body.String(); got != `<meta name="api-token" content="abc123">` {
			t.Errorf("GET %s body = %q", path, got)
		}
		if rr.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("GET %s must not be cacheable", path)
		}
	}
}

func TestPipelineProofreadReadsSettingsPerCall(t *testing.T) {
	var mu sync.Mutex
	var models []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/v1/chat/completions" {
			http.NotFound(w, r)
			return
		}
		var req struct {
			Model string `json:"model"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		models = append(models, req.Model)
		mu.Unlock()
		reply := `{"items":[{"id":0,"text":"hello"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": reply}}},
		})
	}))
	defer srv.Close()

	store, err := settings.Load(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Set(settings.Paths{OllamaURL: srv.URL, OllamaModel: "model-a"}); err != nil {
		t.Fatal(err)
	}
	p := newPipeline(&config.Config{Settings: store})

	src := []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n")
	if _, summary, err := p.ProofreadBytes(context.Background(), src, nil); err != nil {
		t.Fatal(err)
	} else if summary != "cues=1 changed=0 rejected=0 failedBatches=0" {
		t.Errorf("summary = %q", summary)
	}

	if err := store.Set(settings.Paths{OllamaURL: srv.URL, OllamaModel: "model-b"}); err != nil {
		t.Fatal(err)
	}
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.srt"), filepath.Join(dir, "out.srt")
	if err := writeFile(in, src); err != nil {
		t.Fatal(err)
	}
	if _, err := p.ProofreadFile(context.Background(), in, out, nil); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	defer mu.Unlock()
	if len(models) != 2 || models[0] != "model-a" || models[1] != "model-b" {
		t.Errorf("request models = %v, want [model-a model-b]", models)
	}
}

func writeFile(path string, data []byte) error { return os.WriteFile(path, data, 0o644) }

func TestPipelineProofreadReadsRulesPerCall(t *testing.T) {
	const secretRule = "SECRET-RULE-TEXT"
	var mu sync.Mutex
	var systems []string
	fail := false
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&req)
		mu.Lock()
		defer mu.Unlock()
		for _, m := range req.Messages {
			if m.Role == "system" {
				systems = append(systems, m.Content)
			}
		}
		if fail {
			http.Error(w, "boom", http.StatusInternalServerError)
			return
		}
		reply := `{"items":[{"id":0,"text":"hello"}]}`
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": reply}}},
		})
	}))
	defer srv.Close()

	store, err := settings.Load(filepath.Join(t.TempDir(), "settings.json"))
	if err != nil {
		t.Fatal(err)
	}
	set := func(rules string) {
		t.Helper()
		if err := store.Set(settings.Paths{OllamaURL: srv.URL, OllamaModel: "m", ProofreadRules: rules}); err != nil {
			t.Fatal(err)
		}
	}
	p := newPipeline(&config.Config{Settings: store})
	src := []byte("1\n00:00:00,000 --> 00:00:01,000\nhello\n")
	dir := t.TempDir()
	in, out := filepath.Join(dir, "in.srt"), filepath.Join(dir, "out.srt")
	if err := writeFile(in, src); err != nil {
		t.Fatal(err)
	}

	// No rules: the prompt is exactly the unmodified system prompt.
	set("")
	if _, _, err := p.ProofreadBytes(context.Background(), src, nil); err != nil {
		t.Fatal(err)
	}
	// Rules set after the pipeline was built apply to the next call, in both modes.
	set("人名はひらがなで\nAlways write person names in hiragana")
	if _, _, err := p.ProofreadBytes(context.Background(), src, nil); err != nil {
		t.Fatal(err)
	}
	set("second rule")
	if _, err := p.ProofreadFile(context.Background(), in, out, nil); err != nil {
		t.Fatal(err)
	}

	mu.Lock()
	want := []string{
		proofread.SystemPrompt,
		proofread.SystemPrompt + "\n\n追加ルール:\n- 人名はひらがなで\n- Always write person names in hiragana",
		proofread.SystemPrompt + "\n\n追加ルール:\n- second rule",
	}
	if len(systems) != len(want) {
		t.Fatalf("system prompts seen = %d, want %d", len(systems), len(want))
	}
	for i := range want {
		if systems[i] != want[i] {
			t.Errorf("system prompt %d = %q, want %q", i, systems[i], want[i])
		}
	}
	fail = true
	mu.Unlock()

	// Error privacy: a failing run must not leak the rules into its error or summary.
	set(secretRule)
	_, summary, err := p.ProofreadBytes(context.Background(), src, nil)
	if err == nil {
		t.Fatal("expected an error when every batch fails")
	}
	if strings.Contains(err.Error(), secretRule) || strings.Contains(summary, secretRule) {
		t.Errorf("rules leaked: err=%q summary=%q", err, summary)
	}
}
