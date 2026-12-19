package httpapi

import (
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"faster-whisper-gui/internal/settings"
)

type ollamaModelsResp struct {
	Reachable bool     `json:"reachable"`
	Models    []string `json:"models"`
	Error     string   `json:"error"`
}

func getOllamaModels(t *testing.T, s *Server) (int, ollamaModelsResp, string) {
	t.Helper()
	rr := httptest.NewRecorder()
	s.handleOllamaModels(rr, httptest.NewRequest(http.MethodGet, "/api/ollama/models", nil))
	var resp ollamaModelsResp
	if err := json.Unmarshal(rr.Body.Bytes(), &resp); err != nil {
		t.Fatalf("decode: %v: %s", err, rr.Body)
	}
	return rr.Code, resp, rr.Body.String()
}

func TestOllamaModelsEndpointReachable(t *testing.T) {
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"models":[{"name":"a:1"},{"name":"b:2"}]}`))
	}))
	defer fake.Close()
	s := newTestServer(t)
	if err := s.Config.Settings.Set(settings.Paths{OllamaURL: fake.URL}); err != nil {
		t.Fatal(err)
	}
	code, resp, _ := getOllamaModels(t, s)
	if code != 200 || !resp.Reachable || len(resp.Models) != 2 || resp.Models[0] != "a:1" || resp.Error != "" {
		t.Fatalf("code=%d resp=%+v", code, resp)
	}
}

func TestOllamaModelsEndpointUnreachable(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	s := newTestServer(t)
	t.Setenv("FWG_TEST_SECRET_KEY", "topsecretvalue")
	if err := s.Config.Settings.Set(settings.Paths{OllamaURL: "http://" + addr, OllamaKeyEnv: "FWG_TEST_SECRET_KEY"}); err != nil {
		t.Fatal(err)
	}
	code, resp, raw := getOllamaModels(t, s)
	if code != 200 || resp.Reachable || resp.Error == "" || resp.Models == nil || len(resp.Models) != 0 {
		t.Fatalf("code=%d resp=%+v", code, resp)
	}
	if strings.Contains(raw, "topsecretvalue") {
		t.Fatal("API key leaked")
	}
}
