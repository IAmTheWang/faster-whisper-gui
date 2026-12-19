package proofread

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
)

// maxErrBody caps how much of a server error body is copied into an error.
const maxErrBody = 200

// ErrModelNotInstalled is returned by CheckModel when the server lists its
// models and the configured one is not among them.
var ErrModelNotInstalled = errors.New("proofread: model is not installed on the server")

// Client talks to a local Ollama server, using the OpenAI-compatible chat
// endpoint for completions and the native API for model listing. BaseURL may
// be given with or without a trailing "/v1".
type Client struct {
	BaseURL string
	Model   string
	// APIKey is sent as the bearer token; empty means "ollama".
	APIKey string
	// HTTP is the transport client. When nil a client with no overall
	// timeout is used, because a large model can take over a minute per
	// batch; cancellation is left to the request context.
	HTTP *http.Client
}

func (c *Client) httpClient() *http.Client {
	if c.HTTP != nil {
		return c.HTTP
	}
	return http.DefaultClient
}

// base returns BaseURL without a trailing slash and without one trailing /v1.
func (c *Client) base() string {
	b := strings.TrimSuffix(c.BaseURL, "/")
	b = strings.TrimSuffix(b, "/v1")
	return strings.TrimSuffix(b, "/")
}

func (c *Client) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	var rd io.Reader
	if body != nil {
		rd = bytes.NewReader(body)
	}
	req, err := http.NewRequestWithContext(ctx, method, c.base()+path, rd)
	if err != nil {
		return nil, err
	}
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	key := c.APIKey
	if key == "" {
		key = "ollama"
	}
	req.Header.Set("Authorization", "Bearer "+key)
	return c.httpClient().Do(req)
}

// statusError builds an error for a non-2xx response, including at most
// maxErrBody runes of the body.
func statusError(resp *http.Response) error {
	b, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
	msg := strings.TrimSpace(string(b))
	if r := []rune(msg); len(r) > maxErrBody {
		msg = string(r[:maxErrBody]) + "..."
	}
	if msg == "" {
		return fmt.Errorf("proofread: server returned HTTP %d", resp.StatusCode)
	}
	return fmt.Errorf("proofread: server returned HTTP %d: %s", resp.StatusCode, msg)
}

// Chat sends one system and one user message in JSON mode and returns the
// assistant's reply text.
func (c *Client) Chat(ctx context.Context, system, user string, temperature float64) (string, error) {
	payload, err := json.Marshal(map[string]any{
		"model":           c.Model,
		"temperature":     temperature,
		"stream":          false,
		"response_format": map[string]string{"type": "json_object"},
		"messages": []map[string]string{
			{"role": "system", "content": system},
			{"role": "user", "content": user},
		},
	})
	if err != nil {
		return "", err
	}
	resp, err := c.do(ctx, http.MethodPost, "/v1/chat/completions", payload)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return "", statusError(resp)
	}
	var out struct {
		Choices []struct {
			Message struct {
				Content string `json:"content"`
			} `json:"message"`
		} `json:"choices"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return "", fmt.Errorf("proofread: decode chat response: %w", err)
	}
	if len(out.Choices) == 0 {
		return "", errors.New("proofread: chat response has no choices")
	}
	return out.Choices[0].Message.Content, nil
}

// ListModels returns the names of the models installed on the server.
func (c *Client) ListModels(ctx context.Context) ([]string, error) {
	resp, err := c.do(ctx, http.MethodGet, "/api/tags", nil)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode/100 != 2 {
		return nil, statusError(resp)
	}
	var out struct {
		Models []struct {
			Name string `json:"name"`
		} `json:"models"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		return nil, fmt.Errorf("proofread: decode model list: %w", err)
	}
	names := make([]string, 0, len(out.Models))
	for _, m := range out.Models {
		names = append(names, m.Name)
	}
	return names, nil
}

// Ping returns nil when the server answers: any 2xx from /api/tags, else any
// 2xx from /v1/models.
func (c *Client) Ping(ctx context.Context) error {
	var firstErr error
	for _, path := range []string{"/api/tags", "/v1/models"} {
		resp, err := c.do(ctx, http.MethodGet, path, nil)
		if err == nil {
			ok := resp.StatusCode/100 == 2
			if !ok && firstErr == nil {
				firstErr = fmt.Errorf("proofread: server returned HTTP %d", resp.StatusCode)
			}
			resp.Body.Close()
			if ok {
				return nil
			}
			continue
		}
		if firstErr == nil {
			firstErr = err
		}
		if ctx.Err() != nil {
			break
		}
	}
	return firstErr
}

// CheckModel returns ErrModelNotInstalled when the server lists its models
// and c.Model is not among them. When the model list is unavailable it only
// verifies that the server is reachable.
func (c *Client) CheckModel(ctx context.Context) error {
	names, err := c.ListModels(ctx)
	if err != nil {
		return c.Ping(ctx)
	}
	for _, n := range names {
		if n == c.Model || (!strings.Contains(c.Model, ":") && n == c.Model+":latest") {
			return nil
		}
	}
	return fmt.Errorf("%w: %s", ErrModelNotInstalled, c.Model)
}
