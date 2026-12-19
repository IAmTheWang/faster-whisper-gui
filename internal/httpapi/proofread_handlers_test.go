package httpapi

import (
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"faster-whisper-gui/internal/job"
	"faster-whisper-gui/internal/settings"
)

func fakeOllama(t *testing.T, models string) *httptest.Server {
	t.Helper()
	fake := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		w.Write([]byte(`{"models":[` + models + `]}`))
	}))
	t.Cleanup(fake.Close)
	return fake
}

func configureOllama(t *testing.T, s *Server, url, model string) {
	t.Helper()
	if err := s.Config.Settings.Set(settings.Paths{OllamaURL: url, OllamaModel: model}); err != nil {
		t.Fatal(err)
	}
}

func deadURL(t *testing.T) string {
	t.Helper()
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close()
	return "http://" + addr
}

func postProofread(s *Server, body string) *httptest.ResponseRecorder {
	req := httptest.NewRequest(http.MethodPost, "/api/proofread", strings.NewReader(body))
	rr := httptest.NewRecorder()
	s.handleProofread(rr, req)
	return rr
}

func writeSRT(t *testing.T, path string) {
	t.Helper()
	if err := os.WriteFile(path, []byte("1\n00:00:00,000 --> 00:00:01,000\nsecret subtitle text\n\n"), 0o644); err != nil {
		t.Fatal(err)
	}
}

func TestCreateJobProofreadRequiresJapanese(t *testing.T) {
	s, media := newCreateJobServer(t)
	body := `{"mediaPath":` + jsonString(media) + `,"modelId":"tiny","language":"en","proofread":true}`
	rr := postJob(s, body)
	if rr.Code != http.StatusBadRequest {
		t.Fatalf("got %d, want 400: %s", rr.Code, rr.Body)
	}
	if len(s.Store.List()) != 0 {
		t.Fatal("no job should be queued")
	}
}

func TestCreateJobProofreadPreflightOllamaDown(t *testing.T) {
	s, media := newCreateJobServer(t)
	configureOllama(t, s, deadURL(t), "m:1")
	rr := postJob(s, `{"mediaPath":`+jsonString(media)+`,"modelId":"tiny","language":"ja","proofread":true}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "not reachable") {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if len(s.Store.List()) != 0 {
		t.Fatal("no job should be queued")
	}
}

func TestCreateJobProofreadPreflightModelMissing(t *testing.T) {
	s, media := newCreateJobServer(t)
	fake := fakeOllama(t, `{"name":"other:1"}`)
	configureOllama(t, s, fake.URL, "m:1")
	rr := postJob(s, `{"mediaPath":`+jsonString(media)+`,"modelId":"tiny","language":"ja","proofread":true}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "m:1") || !strings.Contains(rr.Body.String(), "not installed") {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if len(s.Store.List()) != 0 {
		t.Fatal("no job should be queued")
	}
}

func TestCreateJobProofreadOK(t *testing.T) {
	s, media := newCreateJobServer(t)
	fake := fakeOllama(t, `{"name":"m:1"}`)
	configureOllama(t, s, fake.URL, "m:1")
	rr := postJob(s, `{"mediaPath":`+jsonString(media)+`,"modelId":"tiny","language":"ja","proofread":true}`)
	if rr.Code != http.StatusAccepted {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	if l := s.Store.List(); len(l) != 1 || !l[0].Request.Proofread {
		t.Fatalf("jobs: %+v", l)
	}
}

func TestProofreadEndpointRejectsFixedInput(t *testing.T) {
	s, media := newCreateJobServer(t)
	p := filepath.Join(filepath.Dir(media), "clip.FIXED.srt")
	writeSRT(t, p)
	if rr := postProofread(s, `{"srtPath":`+jsonString(p)+`}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
}

func TestProofreadEndpointRejectsNonSRT(t *testing.T) {
	s, media := newCreateJobServer(t)
	if rr := postProofread(s, `{"srtPath":`+jsonString(media)+`}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("non-srt: got %d %s", rr.Code, rr.Body)
	}
	missing := filepath.Join(filepath.Dir(media), "nope.srt")
	if rr := postProofread(s, `{"srtPath":`+jsonString(missing)+`}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("missing: got %d %s", rr.Code, rr.Body)
	}
	if rr := postProofread(s, `{"srtPath":"x","extra":1}`); rr.Code != http.StatusBadRequest {
		t.Fatalf("unknown field: got %d", rr.Code)
	}
}

func TestProofreadEndpointOK(t *testing.T) {
	s, media := newCreateJobServer(t)
	fake := fakeOllama(t, `{"name":"m:1"}`)
	configureOllama(t, s, fake.URL, "m:1")
	p := filepath.Join(filepath.Dir(media), "clip.srt")
	writeSRT(t, p)
	rr := postProofread(s, `{"srtPath":`+jsonString(p)+`}`)
	if rr.Code != http.StatusAccepted || !strings.Contains(rr.Body.String(), `"status":"queued"`) {
		t.Fatalf("got %d %s", rr.Code, rr.Body)
	}
	l := s.Store.List()
	if len(l) != 1 || l[0].Request.Kind != job.KindProofread || l[0].Request.InputPath != p {
		t.Fatalf("jobs: %+v", l)
	}
	if _, err := os.Stat(filepath.Join(filepath.Dir(media), "clip.fixed.srt")); err == nil {
		t.Error("submission must not leave an empty output behind")
	}
}

func TestProofreadEndpointConflictWhenOutputBusy(t *testing.T) {
	s, media := newCreateJobServer(t)
	fake := fakeOllama(t, `{"name":"m:1"}`)
	configureOllama(t, s, fake.URL, "m:1")
	p := filepath.Join(filepath.Dir(media), "clip.srt")
	writeSRT(t, p)
	if rr := postProofread(s, `{"srtPath":`+jsonString(p)+`}`); rr.Code != http.StatusAccepted {
		t.Fatalf("first: %d %s", rr.Code, rr.Body)
	}
	if rr := postProofread(s, `{"srtPath":`+jsonString(p)+`}`); rr.Code != http.StatusConflict {
		t.Fatalf("second: got %d, want 409: %s", rr.Code, rr.Body)
	}
}

func TestProofreadEndpointPreflightFailure(t *testing.T) {
	s, media := newCreateJobServer(t)
	p := filepath.Join(filepath.Dir(media), "clip.srt")
	writeSRT(t, p)

	// No model configured.
	rr := postProofread(s, `{"srtPath":`+jsonString(p)+`}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "Settings") {
		t.Fatalf("no model: got %d %s", rr.Code, rr.Body)
	}
	configureOllama(t, s, deadURL(t), "m:1")
	rr = postProofread(s, `{"srtPath":`+jsonString(p)+`}`)
	if rr.Code != http.StatusBadRequest || !strings.Contains(rr.Body.String(), "not reachable") {
		t.Fatalf("down: got %d %s", rr.Code, rr.Body)
	}
	if strings.Contains(rr.Body.String(), "secret subtitle") || len(s.Store.List()) != 0 {
		t.Fatal("leak or job queued")
	}
}
