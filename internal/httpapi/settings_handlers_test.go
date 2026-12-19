package httpapi

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"faster-whisper-gui/internal/config"
)

func newTestServer(t *testing.T) *Server {
	t.Helper()
	cfg, err := config.Load(t.TempDir())
	if err != nil {
		t.Fatalf("config.Load: %v", err)
	}
	return &Server{Config: cfg}
}

func mustWriteExe(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("fake exe"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func putSettings(t *testing.T, s *Server, body string) *httptest.ResponseRecorder {
	t.Helper()
	req := httptest.NewRequest(http.MethodPut, "/api/settings", strings.NewReader(body))
	rr := httptest.NewRecorder()
	s.handleUpdateSettings(rr, req)
	return rr
}

func getSettings(t *testing.T, s *Server) settingsResponse {
	t.Helper()
	req := httptest.NewRequest(http.MethodGet, "/api/settings", nil)
	rr := httptest.NewRecorder()
	s.handleGetSettings(rr, req)
	var resp settingsResponse
	if err := json.NewDecoder(rr.Body).Decode(&resp); err != nil {
		t.Fatalf("decode settings response: %v", err)
	}
	return resp
}

func TestHandleUpdateSettings_OmittedFieldLeftUnchanged(t *testing.T) {
	s := newTestServer(t)
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg.exe")
	mustWriteExe(t, ffmpeg)
	whisper := filepath.Join(t.TempDir(), "whisper-cli.exe")
	mustWriteExe(t, whisper)

	// First call sets ffmpegPath only.
	rr := putSettings(t, s, fmt.Sprintf(`{"ffmpegPath": %q}`, ffmpeg))
	if rr.Code != http.StatusOK {
		t.Fatalf("first PUT: status %d, body %s", rr.Code, rr.Body.String())
	}

	// Second call sets whisperCliPath only, omitting ffmpegPath entirely.
	rr = putSettings(t, s, fmt.Sprintf(`{"whisperCliPath": %q}`, whisper))
	if rr.Code != http.StatusOK {
		t.Fatalf("second PUT: status %d, body %s", rr.Code, rr.Body.String())
	}

	got := getSettings(t, s)
	if got.FfmpegPath != filepath.Clean(ffmpeg) {
		t.Errorf("FfmpegPath = %q, want it left unchanged at %q", got.FfmpegPath, ffmpeg)
	}
	if got.WhisperCliPath != filepath.Clean(whisper) {
		t.Errorf("WhisperCliPath = %q, want %q", got.WhisperCliPath, whisper)
	}
}

func TestHandleUpdateSettings_EmptyStringClearsOverride(t *testing.T) {
	s := newTestServer(t)
	ffmpeg := filepath.Join(t.TempDir(), "ffmpeg.exe")
	mustWriteExe(t, ffmpeg)

	if rr := putSettings(t, s, fmt.Sprintf(`{"ffmpegPath": %q}`, ffmpeg)); rr.Code != http.StatusOK {
		t.Fatalf("set: status %d, body %s", rr.Code, rr.Body.String())
	}
	if got := getSettings(t, s).FfmpegPath; got != filepath.Clean(ffmpeg) {
		t.Fatalf("FfmpegPath after set = %q, want %q", got, ffmpeg)
	}

	if rr := putSettings(t, s, `{"ffmpegPath": ""}`); rr.Code != http.StatusOK {
		t.Fatalf("clear: status %d, body %s", rr.Code, rr.Body.String())
	}
	if got := getSettings(t, s).FfmpegPath; got != "" {
		t.Errorf("FfmpegPath after clearing = %q, want empty (back to default)", got)
	}
}

func TestHandleUpdateSettings_DefaultVideoDirRoundtrip(t *testing.T) {
	s := newTestServer(t)
	videoDir := t.TempDir()

	if rr := putSettings(t, s, fmt.Sprintf(`{"defaultVideoDir": %q}`, videoDir)); rr.Code != http.StatusOK {
		t.Fatalf("set: status %d, body %s", rr.Code, rr.Body.String())
	}
	if got := getSettings(t, s).DefaultVideoDir; got != filepath.Clean(videoDir) {
		t.Fatalf("DefaultVideoDir after set = %q, want %q", got, videoDir)
	}

	if rr := putSettings(t, s, `{"defaultVideoDir": ""}`); rr.Code != http.StatusOK {
		t.Fatalf("clear: status %d, body %s", rr.Code, rr.Body.String())
	}
	if got := getSettings(t, s).DefaultVideoDir; got != "" {
		t.Errorf("DefaultVideoDir after clearing = %q, want empty", got)
	}
}

func TestHandleUpdateSettings_InvalidPathRejected(t *testing.T) {
	s := newTestServer(t)

	rr := putSettings(t, s, `{"ffmpegPath": "C:\\does\\not\\exist.exe"}`)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rr.Code)
	}
	if got := getSettings(t, s).FfmpegPath; got != "" {
		t.Errorf("FfmpegPath after rejected update = %q, want still empty", got)
	}
}

func TestPutSettingsOllamaTriState(t *testing.T) {
	s := newTestServer(t)
	if rr := putSettings(t, s, `{"ollamaUrl":"http://h:1","ollamaModel":"m","ollamaKeyEnv":"K"}`); rr.Code != 200 {
		t.Fatalf("code %d: %s", rr.Code, rr.Body)
	}
	got := getSettings(t, s)
	if got.OllamaURL != "http://h:1" || got.OllamaModel != "m" || got.OllamaKeyEnv != "K" || got.OllamaURLDefault != "http://localhost:11434" {
		t.Fatalf("after store: %+v", got)
	}
	// absent leaves untouched
	putSettings(t, s, `{"ollamaModel":"m2"}`)
	got = getSettings(t, s)
	if got.OllamaURL != "http://h:1" || got.OllamaModel != "m2" || got.OllamaKeyEnv != "K" {
		t.Fatalf("after absent: %+v", got)
	}
	// "" clears
	putSettings(t, s, `{"ollamaUrl":"","ollamaKeyEnv":""}`)
	got = getSettings(t, s)
	if got.OllamaURL != "" || got.OllamaKeyEnv != "" || got.OllamaModel != "m2" {
		t.Fatalf("after clear: %+v", got)
	}
}

func TestPutSettingsRejectsBadOllamaURL(t *testing.T) {
	for _, u := range []string{"ftp://x", "javascript:1", "http://", "localhost:11434", "not a url", "http://h:1/?x=1", "http://h:1/#f", "http://h:1?"} {
		s := newTestServer(t)
		body, _ := json.Marshal(map[string]string{"ollamaUrl": u})
		if rr := putSettings(t, s, string(body)); rr.Code != http.StatusBadRequest {
			t.Errorf("%q: code %d, want 400", u, rr.Code)
		}
		if got := getSettings(t, s); got.OllamaURL != "" {
			t.Errorf("%q: stored %q", u, got.OllamaURL)
		}
	}
}

func TestPutSettingsRejectsOllamaURLCredentials(t *testing.T) {
	s := newTestServer(t)
	if rr := putSettings(t, s, `{"ollamaUrl":"http://good:11434"}`); rr.Code != 200 {
		t.Fatalf("setup PUT: %d", rr.Code)
	}
	for _, u := range []string{"http://user:pass@host:11434", "http://user@host"} {
		body, _ := json.Marshal(map[string]string{"ollamaUrl": u})
		rr := putSettings(t, s, string(body))
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%q: code %d, want 400", u, rr.Code)
		}
		if strings.Contains(rr.Body.String(), "pass") || strings.Contains(rr.Body.String(), "user") {
			t.Errorf("%q: response echoes input: %s", u, rr.Body)
		}
		if got := getSettings(t, s); got.OllamaURL != "http://good:11434" {
			t.Errorf("%q: stored URL changed to %q", u, got.OllamaURL)
		}
	}
}

func TestPutSettingsProofreadRules(t *testing.T) {
	s := newTestServer(t)
	rules := "Always write person names in hiragana\n人名はひらがなで書く"
	body, _ := json.Marshal(map[string]string{"proofreadRules": "  " + rules + "\r\n\r\n"})
	if rr := putSettings(t, s, string(body)); rr.Code != http.StatusOK {
		t.Fatalf("set: %d %s", rr.Code, rr.Body)
	}
	// stored trimmed; internal newlines (and CRLF normalized) kept
	if got := getSettings(t, s).ProofreadRules; got != rules {
		t.Fatalf("stored %q, want %q", got, rules)
	}
	// absent leaves it untouched
	putSettings(t, s, `{"ollamaModel":"m"}`)
	if got := getSettings(t, s).ProofreadRules; got != rules {
		t.Fatalf("after absent: %q", got)
	}
	// "" clears, and so does whitespace-only
	if rr := putSettings(t, s, `{"proofreadRules":""}`); rr.Code != http.StatusOK {
		t.Fatalf("clear: %d", rr.Code)
	}
	if got := getSettings(t, s).ProofreadRules; got != "" {
		t.Fatalf("after clear: %q", got)
	}
	putSettings(t, s, string(body))
	if rr := putSettings(t, s, `{"proofreadRules":" \n \n"}`); rr.Code != http.StatusOK {
		t.Fatalf("clear with blanks: %d", rr.Code)
	}
	if got := getSettings(t, s).ProofreadRules; got != "" {
		t.Fatalf("after blank clear: %q", got)
	}
}

func TestPutSettingsProofreadRulesSizeCap(t *testing.T) {
	s := newTestServer(t)
	atCap := strings.Repeat("a", maxProofreadRulesBytes)
	body, _ := json.Marshal(map[string]string{"proofreadRules": atCap})
	if rr := putSettings(t, s, string(body)); rr.Code != http.StatusOK {
		t.Fatalf("at cap: %d %s", rr.Code, rr.Body)
	}
	// The cap is in bytes: 667 three-byte runes exceed 2000.
	for _, over := range []string{atCap + "a", strings.Repeat("あ", maxProofreadRulesBytes/3+1)} {
		body, _ := json.Marshal(map[string]string{"proofreadRules": over})
		rr := putSettings(t, s, string(body))
		if rr.Code != http.StatusBadRequest {
			t.Fatalf("over cap: %d, want 400", rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "too long") || strings.Contains(rr.Body.String(), "aaaa") || strings.Contains(rr.Body.String(), "あ") {
			t.Errorf("body should be fixed text without echoing rules: %s", rr.Body)
		}
	}
	if got := getSettings(t, s).ProofreadRules; got != atCap {
		t.Errorf("rejected update changed the stored rules")
	}
}

func TestPutSettingsProofreadRulesRejectsControlChars(t *testing.T) {
	s := newTestServer(t)
	if rr := putSettings(t, s, `{"proofreadRules":"keep me"}`); rr.Code != http.StatusOK {
		t.Fatal(rr.Code)
	}
	for _, bad := range []string{"a\u0000b", "a\tb", "a\rb", "a\u001bb", "a\u007fb", "a\u0085b"} {
		body, _ := json.Marshal(map[string]string{"proofreadRules": bad})
		rr := putSettings(t, s, string(body))
		if rr.Code != http.StatusBadRequest {
			t.Errorf("%q: code %d, want 400", bad, rr.Code)
		}
		if !strings.Contains(rr.Body.String(), "control characters") {
			t.Errorf("%q: unexpected body %s", bad, rr.Body)
		}
	}
	if got := getSettings(t, s).ProofreadRules; got != "keep me" {
		t.Errorf("rejected update changed the stored rules: %q", got)
	}
}
