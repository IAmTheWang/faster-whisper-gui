package httpapi

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"

	"faster-whisper-gui/internal/fsbrowse"
	"faster-whisper-gui/internal/job"
	"faster-whisper-gui/internal/proofread"
)

type proofreadRequest struct {
	SRTPath string `json:"srtPath"`
}

// preflightOllama checks, before a job is queued, that the configured Ollama
// server is reachable and has the configured model. Messages are fixed text
// plus the URL and model name (configuration, never subtitle or server text).
func (s *Server) preflightOllama(ctx context.Context) error {
	model := s.Config.EffectiveOllamaModel()
	if model == "" {
		return errors.New("no Ollama model is selected for proofreading; choose one in Settings")
	}
	ctx, cancel := context.WithTimeout(ctx, ollamaProbeTimeout)
	defer cancel()
	err := s.newProofreadClient().CheckModel(ctx)
	switch {
	case err == nil:
		return nil
	case errors.Is(err, proofread.ErrModelNotInstalled):
		return fmt.Errorf("the Ollama model %q is not installed; pull it or choose another in Settings", model)
	default:
		return fmt.Errorf("the Ollama server is not reachable at %s; start it or check the address in Settings", s.Config.EffectiveOllamaURL())
	}
}

// handleProofread queues a standalone proofreading job for an existing .srt.
// The output is written next to it as <name>.fixed.srt; the input is never
// modified, and an already-proofread (.fixed.srt) file is refused.
func (s *Server) handleProofread(w http.ResponseWriter, r *http.Request) {
	var req proofreadRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	srtPath, err := fsbrowse.ValidateSRTFile(req.SRTPath)
	if err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid subtitle path: "+err.Error())
		return
	}
	if strings.HasSuffix(strings.ToLower(srtPath), ".fixed.srt") {
		writeErrorMsg(w, http.StatusBadRequest, "this subtitle has already been proofread (.fixed.srt)")
		return
	}
	if err := s.preflightOllama(r.Context()); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, err.Error())
		return
	}
	s.submitJob(w, job.Request{Kind: job.KindProofread, InputPath: srtPath})
}
