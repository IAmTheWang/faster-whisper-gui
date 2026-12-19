package httpapi

import (
	"context"
	"net/http"
	"time"

	"faster-whisper-gui/internal/proofread"
)

// ollamaProbeTimeout bounds the model-list probe so a dead host can't hang the
// settings page.
const ollamaProbeTimeout = 5 * time.Second

// newProofreadClient builds an Ollama client from the effective settings.
func (s *Server) newProofreadClient() *proofread.Client {
	return &proofread.Client{
		BaseURL: s.Config.EffectiveOllamaURL(),
		Model:   s.Config.EffectiveOllamaModel(),
		APIKey:  s.Config.EffectiveOllamaAPIKey(),
	}
}

type ollamaModelsResponse struct {
	Reachable bool     `json:"reachable"`
	Models    []string `json:"models"`
	Error     string   `json:"error"`
}

// handleOllamaModels lists the models installed on the configured Ollama
// server. An unreachable server is data, not an HTTP error: the response is
// always 200 and the error is a short fixed message (no server body, no key).
func (s *Server) handleOllamaModels(w http.ResponseWriter, r *http.Request) {
	ctx, cancel := context.WithTimeout(r.Context(), ollamaProbeTimeout)
	defer cancel()
	models, err := s.newProofreadClient().ListModels(ctx)
	if err != nil {
		writeJSON(w, http.StatusOK, ollamaModelsResponse{Models: []string{}, Error: "could not reach the Ollama server"})
		return
	}
	writeJSON(w, http.StatusOK, ollamaModelsResponse{Reachable: true, Models: models})
}
