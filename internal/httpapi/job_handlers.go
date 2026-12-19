package httpapi

import (
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"faster-whisper-gui/internal/fsbrowse"
	"faster-whisper-gui/internal/job"
	"faster-whisper-gui/internal/transcribe"
)

type createJobRequest struct {
	MediaPath  string `json:"mediaPath"`
	ModelID    string `json:"modelId"`
	Language   string `json:"language"`
	OutputMode string `json:"outputMode"`
	OutputDir  string `json:"outputDir,omitempty"`
	MaxLen     int    `json:"maxLen,omitempty"`
	MaxContext int    `json:"maxContext,omitempty"`
	Proofread  bool   `json:"proofread,omitempty"`
}

var languageCodeRE = regexp.MustCompile(`^(auto|[a-z]{2,3})$`)

// validateJobOptions bounds the free-form engine options. Language is passed
// to whisper-cli as an argv value, so it must not be able to look like a flag.
func validateJobOptions(req createJobRequest) error {
	if req.Language != "" && !languageCodeRE.MatchString(req.Language) {
		return fmt.Errorf("invalid language %q", req.Language)
	}
	if req.Proofread && req.Language != "ja" {
		return fmt.Errorf("proofreading is only available for Japanese")
	}
	if req.MaxLen < 0 || req.MaxLen > 1000 {
		return fmt.Errorf("maxLen must be between 0 and 1000")
	}
	if req.MaxContext < -1 || req.MaxContext > 4096 {
		return fmt.Errorf("maxContext must be between -1 and 4096")
	}
	return nil
}

type createJobResponse struct {
	JobID  string `json:"jobId"`
	Status string `json:"status"`
}

// handleCreateJob validates the request end to end — media file exists,
// output directory exists, model is known, target SRT path is currently
// writable — before enqueueing, so a bad request fails immediately instead
// of after a possibly multi-minute transcription run.
func (s *Server) handleCreateJob(w http.ResponseWriter, r *http.Request) {
	var req createJobRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}

	if err := validateJobOptions(req); err != nil {
		writeError(w, http.StatusBadRequest, err)
		return
	}

	mediaPath, err := fsbrowse.ValidateMediaFile(req.MediaPath)
	if err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid media path: "+err.Error())
		return
	}

	outputMode := job.OutputMode(req.OutputMode)
	if outputMode == "" {
		outputMode = job.OutputSameAsSource
	}

	var outputDir string
	switch outputMode {
	case job.OutputSameAsSource:
		// no extra validation needed — the source file's own directory is already known-good
	case job.OutputCustom:
		outputDir, err = fsbrowse.ValidateAbsDir(req.OutputDir)
		if err != nil {
			writeErrorMsg(w, http.StatusBadRequest, "invalid output directory: "+err.Error())
			return
		}
	default:
		writeErrorMsg(w, http.StatusBadRequest, "unknown outputMode: "+req.OutputMode)
		return
	}

	models, err := transcribe.ScanModels(s.Config.EffectiveModelsDir())
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	var modelPath string
	for _, m := range models {
		if m.ID == req.ModelID {
			modelPath = m.Path
			break
		}
	}
	if modelPath == "" {
		writeErrorMsg(w, http.StatusBadRequest, "model not found: "+req.ModelID)
		return
	}

	// Fail now rather than after the job has been queued: a missing binary would
	// otherwise only surface as a failed job.
	for _, bin := range []struct{ name, path string }{
		{"whisper-cli.exe", s.Config.EffectiveWhisperCliPath()},
		{"ffmpeg.exe", s.Config.EffectiveFfmpegPath()},
	} {
		if info, err := os.Stat(bin.path); err != nil || info.IsDir() {
			writeErrorMsg(w, http.StatusBadRequest, fmt.Sprintf("%s was not found at %s; set its location in Settings", bin.name, bin.path))
			return
		}
	}

	jobReq := job.Request{
		MediaPath:  mediaPath,
		ModelID:    req.ModelID,
		ModelPath:  modelPath,
		Language:   req.Language,
		OutputMode: outputMode,
		OutputDir:  outputDir,
		MaxLen:     req.MaxLen,
		MaxContext: req.MaxContext,
		Proofread:  req.Proofread,
	}

	if req.Proofread {
		// Fail now rather than after a long transcription: the LLM pass would
		// only surface a missing server or model at the very end.
		if err := s.preflightOllama(r.Context()); err != nil {
			writeErrorMsg(w, http.StatusBadRequest, err.Error())
			return
		}
	}
	s.submitJob(w, jobReq)
}

// submitJob runs the checks shared by every entry point once the request is
// validated — the target subtitle is not claimed by another unfinished job
// and is writable — then enqueues it and writes the response. The queue's own
// check in Submit stays the authority; the loop here is the friendlier fast
// path with a clearer message.
func (s *Server) submitJob(w http.ResponseWriter, jobReq job.Request) {
	srtPath := job.OutputPath(jobReq)

	// Two unfinished jobs writing the same .srt would silently clobber each
	// other; refuse the second one up front.
	for _, other := range s.Store.List() {
		if other.Status.IsTerminal() {
			continue
		}
		// An unfinished proofread job is also reading its input, so that file
		// is busy as somebody else's output target too.
		if strings.EqualFold(job.OutputPath(other.Request), srtPath) ||
			(other.Request.Kind == job.KindProofread && strings.EqualFold(filepath.Clean(other.Request.InputPath), srtPath)) {
			writeErrorMsg(w, http.StatusConflict, "another unfinished job is already writing "+srtPath)
			return
		}
	}
	if err := fsbrowse.EnsureWritable(srtPath); err != nil {
		writeErrorMsg(w, http.StatusConflict, "target subtitle file is not writable (it may be open in a media player): "+err.Error())
		return
	}

	j, err := s.Queue.Submit(jobReq)
	if errors.Is(err, job.ErrDuplicateTarget) {
		// Authoritative check: Submit holds a lock across check+add, closing the
		// race the early pre-check above can't (two parallel POSTs both passing it).
		writeErrorMsg(w, http.StatusConflict, "another unfinished job is already writing "+srtPath)
		return
	}
	if errors.Is(err, job.ErrQueueClosed) {
		writeErrorMsg(w, http.StatusServiceUnavailable, "the server is shutting down")
		return
	}
	if errors.Is(err, job.ErrQueueFull) {
		writeErrorMsg(w, http.StatusTooManyRequests, "too many jobs are waiting; try again once some have finished")
		return
	}
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}

	writeJSON(w, http.StatusAccepted, createJobResponse{JobID: j.ID, Status: string(job.StatusQueued)})
}

func (s *Server) handleListJobs(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, s.Store.List())
}

func (s *Server) handleGetJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	j, ok := s.Store.Get(id)
	if !ok {
		writeErrorMsg(w, http.StatusNotFound, "job not found")
		return
	}
	writeJSON(w, http.StatusOK, j)
}

func (s *Server) handleCancelJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	if _, ok := s.Store.Get(id); !ok {
		writeErrorMsg(w, http.StatusNotFound, "job not found")
		return
	}
	if !s.Queue.Cancel(id) {
		writeErrorMsg(w, http.StatusConflict, "job has already finished")
		return
	}
	w.WriteHeader(http.StatusAccepted)
}

// handlePauseJob / handleResumeJob freeze and thaw a transcribing job's
// process. Both are bodiless like cancel.
func (s *Server) handlePauseJob(w http.ResponseWriter, r *http.Request) {
	s.pauseOrResume(w, r, s.Queue.Pause, job.ErrNotRunning, "job is not transcribing, so it cannot be paused")
}

func (s *Server) handleResumeJob(w http.ResponseWriter, r *http.Request) {
	s.pauseOrResume(w, r, s.Queue.Resume, job.ErrNotPaused, "job is not paused")
}

func (s *Server) pauseOrResume(w http.ResponseWriter, r *http.Request, do func(string) error, conflict error, conflictMsg string) {
	id := r.PathValue("id")
	if _, ok := s.Store.Get(id); !ok {
		writeErrorMsg(w, http.StatusNotFound, "job not found")
		return
	}
	switch err := do(id); {
	case err == nil:
		w.WriteHeader(http.StatusAccepted)
	case errors.Is(err, conflict):
		writeErrorMsg(w, http.StatusConflict, conflictMsg)
	default:
		writeError(w, http.StatusInternalServerError, err)
	}
}

type queueStateResponse struct {
	Paused bool `json:"paused"`
}

func (s *Server) handleQueueState(w http.ResponseWriter, r *http.Request) {
	writeJSON(w, http.StatusOK, queueStateResponse{Paused: s.Queue.Held()})
}

// handlePauseQueue / handleResumeQueue hold and release the whole queue.
func (s *Server) handlePauseQueue(w http.ResponseWriter, r *http.Request) {
	err := s.Queue.PauseAll()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, queueStateResponse{Paused: s.Queue.Held()})
}

func (s *Server) handleResumeQueue(w http.ResponseWriter, r *http.Request) {
	err := s.Queue.ResumeAll()
	if err != nil {
		writeError(w, http.StatusInternalServerError, err)
		return
	}
	writeJSON(w, http.StatusOK, queueStateResponse{Paused: s.Queue.Held()})
}

type exportJobRequest struct {
	DestDir string `json:"destDir"`
}

type exportJobResponse struct {
	DestPath string `json:"destPath"`
}

// handleExportJob copies an already-finished job's SRT into a user-chosen
// folder, on top of the automatic write it already got next to the source
// file (or its custom output dir) when the job completed. This is an additive
// "save a copy" action, not a replacement for that automatic write.
func (s *Server) handleExportJob(w http.ResponseWriter, r *http.Request) {
	id := r.PathValue("id")
	j, ok := s.Store.Get(id)
	if !ok {
		writeErrorMsg(w, http.StatusNotFound, "job not found")
		return
	}
	if j.Status != job.StatusDone {
		writeErrorMsg(w, http.StatusConflict, "job has not finished yet")
		return
	}

	var req exportJobRequest
	if err := decodeJSON(w, r, &req); err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid JSON body: "+err.Error())
		return
	}
	destDir, err := fsbrowse.ValidateAbsDir(req.DestDir)
	if err != nil {
		writeErrorMsg(w, http.StatusBadRequest, "invalid destination directory: "+err.Error())
		return
	}

	destPath := filepath.Join(destDir, filepath.Base(j.SRTPath))
	if err := fsbrowse.CopyFile(j.SRTPath, destPath); err != nil {
		// The source being gone is a "not found"; anything else (destination
		// permissions, disk full) is a failure on this machine, not a conflict
		// with the client's request.
		status := http.StatusInternalServerError
		if _, statErr := os.Stat(j.SRTPath); errors.Is(statErr, fs.ErrNotExist) {
			status = http.StatusNotFound
		}
		writeErrorMsg(w, status, "could not copy subtitle file: "+err.Error())
		return
	}

	writeJSON(w, http.StatusOK, exportJobResponse{DestPath: destPath})
}
