package proofread

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

func TestChatSendsJSONModeAndTemperature(t *testing.T) {
	var gotPath, gotAuth string
	var body map[string]any
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotPath = r.URL.Path
		gotAuth = r.Header.Get("Authorization")
		_ = json.NewDecoder(r.Body).Decode(&body)
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"{\"ok\":1}"}}]}`))
	}))
	defer srv.Close()

	// A trailing /v1 on BaseURL must be tolerated.
	c := &Client{BaseURL: srv.URL + "/v1/", Model: "qwen"}
	out, err := c.Chat(context.Background(), "sys", "usr", 0.2)
	if err != nil {
		t.Fatal(err)
	}
	if out != `{"ok":1}` {
		t.Errorf("content = %q", out)
	}
	if gotPath != "/v1/chat/completions" {
		t.Errorf("path = %q", gotPath)
	}
	if gotAuth != "Bearer ollama" {
		t.Errorf("auth = %q", gotAuth)
	}
	if body["model"] != "qwen" || body["temperature"] != 0.2 {
		t.Errorf("body = %v", body)
	}
	rf, _ := body["response_format"].(map[string]any)
	if rf["type"] != "json_object" {
		t.Errorf("response_format = %v", body["response_format"])
	}
	msgs, _ := body["messages"].([]any)
	if len(msgs) != 2 {
		t.Errorf("messages = %v", body["messages"])
	}
}

func TestChatUsesAPIKey(t *testing.T) {
	var gotAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotAuth = r.Header.Get("Authorization")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"x"}}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "m", APIKey: "sk-1"}
	if _, err := c.Chat(context.Background(), "s", "u", 0); err != nil {
		t.Fatal(err)
	}
	if gotAuth != "Bearer sk-1" {
		t.Errorf("auth = %q", gotAuth)
	}
}

func TestChatErrorStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(500)
		_, _ = w.Write([]byte(strings.Repeat("x", 1000)))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "m"}
	_, err := c.Chat(context.Background(), "s", "u", 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if !strings.Contains(err.Error(), "500") {
		t.Errorf("error lacks status: %v", err)
	}
	if len(err.Error()) > 400 || strings.Contains(err.Error(), strings.Repeat("x", 201)) {
		t.Errorf("error echoes too much body: %d chars", len(err.Error()))
	}
}

func TestChatNoChoices(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"choices":[]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "m"}
	if _, err := c.Chat(context.Background(), "s", "u", 0); err == nil {
		t.Fatal("expected error")
	}
}

func TestListModels(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api/tags" {
			http.NotFound(w, r)
			return
		}
		_, _ = w.Write([]byte(`{"models":[{"name":"a:1"},{"name":"b:2"}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL}
	got, err := c.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != "a:1" || got[1] != "b:2" {
		t.Errorf("got %v", got)
	}
}

func TestCheckModelMissing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"name":"a:1"}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "zzz"}
	if err := c.CheckModel(context.Background()); !errors.Is(err, ErrModelNotInstalled) {
		t.Fatalf("err = %v", err)
	}
	c.Model = "a:1"
	if err := c.CheckModel(context.Background()); err != nil {
		t.Fatalf("installed model: %v", err)
	}
}

func TestCheckModelTagsUnavailable(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/v1/models" {
			_, _ = w.Write([]byte(`{"data":[]}`))
			return
		}
		http.NotFound(w, r)
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "whatever"}
	if err := c.CheckModel(context.Background()); err != nil {
		t.Fatalf("err = %v", err)
	}
	if err := c.Ping(context.Background()); err != nil {
		t.Fatalf("ping = %v", err)
	}
}

func TestPingUnreachable(t *testing.T) {
	srv := httptest.NewServer(http.NotFoundHandler())
	url := srv.URL
	srv.Close()
	c := &Client{BaseURL: url}
	if err := c.Ping(context.Background()); err == nil {
		t.Fatal("expected error")
	}
}

func TestChatHonorsContextCancel(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)
	c := &Client{BaseURL: srv.URL, Model: "m"}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	start := time.Now()
	_, err := c.Chat(ctx, "s", "u", 0)
	if err == nil {
		t.Fatal("expected error")
	}
	if time.Since(start) > 3*time.Second {
		t.Errorf("cancel not honored promptly")
	}
}

func TestCheckModelUntaggedMatchesLatest(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_, _ = w.Write([]byte(`{"models":[{"name":"a:latest"},{"name":"x:14b"}]}`))
	}))
	defer srv.Close()
	c := &Client{BaseURL: srv.URL, Model: "a"}
	if err := c.CheckModel(context.Background()); err != nil {
		t.Fatalf("untagged a vs a:latest: %v", err)
	}
	c.Model = "x:7b"
	if err := c.CheckModel(context.Background()); !errors.Is(err, ErrModelNotInstalled) {
		t.Fatalf("x:7b must not match x:14b, err = %v", err)
	}
	c.Model = "x"
	if err := c.CheckModel(context.Background()); !errors.Is(err, ErrModelNotInstalled) {
		t.Fatalf("untagged x must not match x:14b, err = %v", err)
	}
}
