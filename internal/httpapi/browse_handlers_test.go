package httpapi

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"testing"

	"faster-whisper-gui/internal/fsbrowse"
)

func TestBrowseSRTKind(t *testing.T) {
	s := newTestServer(t)
	dir := t.TempDir()
	for _, n := range []string{"a.srt", "B.SRT", "clip.mp4", "notes.txt"} {
		if err := os.WriteFile(filepath.Join(dir, n), []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(dir, "sub"), 0o755); err != nil {
		t.Fatal(err)
	}
	rr := httptest.NewRecorder()
	s.handleBrowse(rr, httptest.NewRequest(http.MethodGet, "/api/browse?kind=srt&path="+url.QueryEscape(dir), nil))
	if rr.Code != 200 {
		t.Fatalf("got %d: %s", rr.Code, rr.Body)
	}
	var l fsbrowse.Listing
	if err := json.Unmarshal(rr.Body.Bytes(), &l); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range l.Entries {
		got[e.Name] = e.Type
	}
	want := map[string]string{"sub": "dir", "a.srt": "subtitle", "B.SRT": "subtitle"}
	if len(got) != len(want) {
		t.Fatalf("got %v, want %v", got, want)
	}
	for k, v := range want {
		if got[k] != v {
			t.Fatalf("got %v, want %v", got, want)
		}
	}
}
