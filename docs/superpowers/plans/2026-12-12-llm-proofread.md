# LLM Subtitle Proofreading Implementation Plan

> **For agentic workers:** REQUIRED SUB-SKILL: Use superpowers:subagent-driven-development (recommended) or superpowers:executing-plans to implement this plan task-by-task. Steps use checkbox (`- [ ]`) syntax for tracking.

**Goal:** Add optional LLM proofreading of Japanese subtitles to faster-whisper-gui: (A) as a stage after transcription, (B) as a standalone job on an existing `.srt`.

**Architecture:** A new Go package `internal/proofread` (SRT parse/write, similarity guard, OpenAI-compatible chat client, batch engine, sidecar cache) is injected into `job.Pipeline` as a function field, like `ExtractAudio`. The queue gains a `proofreading` status, a job kind for B, and the stage for A. `httpapi`, `settings`, `fsbrowse` and the web UI get the matching switches and fields.

**Tech Stack:** Go (stdlib `net/http`, `httptest` for fakes), TypeScript/Vite/vitest (bun), no new dependencies.

**Spec:** `docs/superpowers/specs/2026-12-12-llm-proofread-design.md` (read §7 "Calls added after the builder check" and the revised "Cancel" bullet first).

## Global Constraints

- Windows only; server binds `127.0.0.1` only; state-changing requests are JSON (`hostGuard`).
- Module path `faster-whisper-gui`; no new Go or npm dependencies; single `.exe`.
- New settings use `*string` tri-state in `PUT /api/settings`; paths via `fsbrowse.Validate*`; writes via `internal/atomicfile`.
- Defaults (constants, not settings): batch 30 cues, context 3 cues each side, `maxChange` 0.5 (reject an edit when similarity < 0.5), retries 3 at temperatures 0.1/0.4/0.7, failed batch split into groups of 10 (all-or-nothing) before giving up.
- Ollama base URL default `http://localhost:11434`; chat via `/v1/chat/completions` with `response_format: {"type":"json_object"}`; model list via `/api/tags`.
- A writes the proofread result as `<name>.srt` (no raw copy). B writes `<name>.fixed.srt` next to the input, never overwrites the input, rejects inputs already named `*.fixed.srt`.
- Subtitle text must never be logged, put in job `message`/`error`, or echoed in API errors; only counts.
- Japanese only (`language == "ja"` for A; B has no language field and is Japanese by definition).
- `scripts/build.ps1` (gofmt, `go vet`, `go test`, frontend tests/typecheck/build) must pass at the end of every task that touches its area.
- Commit steps below: the user has not yet authorized commits in this repo. Ask once before Task 1 whether to commit per task; if not, skip the commit steps.

## Review Focus

Inputs and conditions the spec implies but no obvious task test covers; each has a test in the owning task.

1. Ollama not running or model not installed at submit time → clear 4xx, nothing enqueued (Task 7).
2. A multi-line cue (two text lines) edited by the model must not lose its line break structure when unchanged, and a changed cue must stay a valid SRT block (Task 1, Task 3).
3. Model returns empty text, extra/missing ids, text containing newlines, or non-JSON → batch counted failed, original kept, never a panic (Task 3).
4. Input `.srt` with BOM and CRLF round-trips byte-for-byte when nothing changes (Task 1).
5. Cancel at each stage: during transcription (nothing delivered), during A proofreading (cleaned subtitle delivered, status `canceled`), during B (nothing written) (Task 6).
6. Japanese file names, long paths, and a B input that is also the target of an unfinished A job (Task 6, Task 7).

## File Structure

| File | Responsibility |
|---|---|
| `internal/proofread/srt.go` | `Cue`, `ParseSRT`, `WriteSRT` (timing lines verbatim; BOM/CRLF kept) |
| `internal/proofread/similarity.go` | `Similarity` (difflib-compatible ratio over runes) |
| `internal/proofread/client.go` | `Client`: `Chat`, `ListModels`, `Ping` |
| `internal/proofread/engine.go` | `Run` batch engine, `Stats`, prompt constants |
| `internal/proofread/file.go` | `ProofreadFile` (B) and `ProofreadCues` helper for A, sidecar cache |
| `internal/job/job.go`, `queue.go`, `outputpath.go` | status, kinds, stage, output paths |
| `internal/settings`, `internal/config`, `internal/httpapi/*` | settings, model list, pre-flight, handlers |
| `internal/fsbrowse` | `.srt` listing and validation |
| `internal/appserver/appserver.go` | wiring |
| `web/src/*` | UI, API types, status labels |
| `docs/superpowers/specs/reference/proofread_srt.py` | behavioural reference (copy of prototype) |

---

### Task 1: SRT parse/write and similarity

**Files:**
- Create: `internal/proofread/srt.go`, `internal/proofread/similarity.go`
- Test: `internal/proofread/srt_test.go`, `internal/proofread/similarity_test.go`

**Interfaces:**
- Produces:
  - `type Cue struct { Index int; Timing string; Lines []string }`
  - `type File struct { Cues []Cue; BOM bool; CRLF bool; TrailingNewline bool }`
  - `func ParseSRT(data []byte) (File, error)` — errors only when no cue parses
  - `func WriteSRT(f File) []byte`
  - `func (c Cue) Text() string` — lines joined with a single space (what the model sees)
  - `func Similarity(a, b string) float64` — equals Python `difflib.SequenceMatcher(None, a, b).ratio()` on runes (2·M/T; both empty → 1.0)

- [ ] **Step 1: Write failing tests.** `TestParseWriteRoundTripBOMCRLF` (BOM + CRLF + no trailing newline input equals `WriteSRT(ParseSRT(x))` byte-for-byte); `TestParseKeepsMultiLineCue` (2-line cue → `len(Lines)==2`, `Text()` joins with a space); `TestParseRejectsGarbage` (non-SRT → error); `TestSimilarity` table: identical → 1.0, `"abc"` vs `"abd"` → `2*2/6`, one empty vs non-empty → 0, both empty → 1, Japanese pair `"今日は"` vs `"今日わ"` → `2*2/6`.
- [ ] **Step 2: Run** `go test ./internal/proofread/ -run 'Parse|Similarity'` — expect FAIL (undefined).
- [ ] **Step 3: Implement** the types and functions above. `Timing` is kept as the raw line (`00:00:01,000 --> 00:00:02,500`) so times are never reformatted. `Similarity`: Ratcliff–Obershelp (longest common block, recurse left and right); no autojunk (cues are short).
- [ ] **Step 4: Run** the same command — expect PASS; then `gofmt -l internal/proofread` prints nothing.
- [ ] **Step 5: Commit** `feat(proofread): SRT parse/write and similarity ratio`.

---

### Task 2: Ollama / OpenAI-compatible client

**Files:**
- Create: `internal/proofread/client.go`
- Test: `internal/proofread/client_test.go` (uses `httptest.NewServer`)

**Interfaces:**
- Produces:
  - `type Client struct { BaseURL, Model, APIKey string; HTTP *http.Client }`
  - `func (c *Client) Chat(ctx context.Context, system, user string, temperature float64) (string, error)` — POST `{BaseURL}/v1/chat/completions` with `response_format` json_object, header `Authorization: Bearer <APIKey or "ollama">`, returns `choices[0].message.content`
  - `func (c *Client) ListModels(ctx context.Context) ([]string, error)` — GET `{BaseURL}/api/tags`, returns model names
  - `func (c *Client) Ping(ctx context.Context) error` — nil if reachable (any 2xx from `/api/tags`, else falls back to GET `/v1/models`)
  - `var ErrModelNotInstalled = errors.New(...)`; `func (c *Client) CheckModel(ctx) error` returns it when `ListModels` works and lacks `c.Model`; when `/api/tags` is unavailable it degrades to `Ping`.

- [ ] **Step 1: Failing tests** with a fake server: `TestChatSendsJSONModeAndTemperature` (asserts path, body fields `model`, `temperature`, `response_format.type`), `TestChatErrorStatus` (500 → error without echoing body text longer than 200 chars), `TestListModels`, `TestCheckModelMissing` (→ `errors.Is(err, ErrModelNotInstalled)`), `TestCheckModelTagsUnavailable` (`/api/tags` 404, `/v1/models` 200 → nil), `TestChatHonorsContextCancel`.
- [ ] **Step 2: Run** `go test ./internal/proofread/ -run 'Chat|ListModels|CheckModel'` — expect FAIL.
- [ ] **Step 3: Implement.** Default `HTTP` to a client with no overall timeout (a 14B batch can take over a minute) but use the request context; strip a trailing `/` and a trailing `/v1` from `BaseURL` once so both `http://localhost:11434` and `http://localhost:11434/v1` work.
- [ ] **Step 4: Run** — expect PASS.
- [ ] **Step 5: Commit** `feat(proofread): Ollama/OpenAI-compatible client`.

---

### Task 3: Batch engine

**Files:**
- Create: `internal/proofread/engine.go`, `docs/superpowers/specs/reference/proofread_srt.py` (copy of `~/.claude/skills/whisper-srt-fix/scripts/proofread_srt.py`, the post-fix version)
- Test: `internal/proofread/engine_test.go`

**Interfaces:**
- Consumes: `Cue`, `Similarity` (Task 1).
- Produces:
  - `type ChatFunc func(ctx context.Context, system, user string, temperature float64) (string, error)`
  - `type Stats struct { Cues, Changed, Rejected, FailedBatches, Batches int }`
  - `type Result struct { Texts []string; Stats Stats; Done map[int][]string }` — `Texts[i]` is the final single-line text per cue index; `Done` holds per-batch-start results for the cache (Task 4)
  - `func Run(ctx context.Context, chat ChatFunc, texts []string, done map[int]map[int]string, onProgress func(batchesDone, batches int)) (Result, error)` — `done` is prior cached batch results (batch start → id → text); returns `ctx.Err()` if canceled
  - Constants `BatchSize=30`, `ContextCues=3`, `MaxChange=0.5`, `Retries=3`, `SplitSize=10`, `SystemPrompt` (verbatim from the reference script's `SYSTEM`), `PromptVersion = "1"`
  - `func BuildUser(texts []string, lo, hi int) string` (format identical to the script's `build_user`: context lines prefixed `[文脈] `, batch lines `id<TAB>text`)

- [ ] **Step 1: Copy the reference script** into `docs/superpowers/specs/reference/` and add `SystemPrompt` by copying its `SYSTEM` string.
- [ ] **Step 2: Failing tests** with a scripted `ChatFunc`: `TestRunAppliesEdits`, `TestRunRejectsLargeRewrite` (reply with similarity < 0.5 → `Rejected==1`, text unchanged), `TestRunIdMismatchRetriesThenSplits` (first replies drop an id; after 3 tries the batch is retried as groups of 10 and succeeds), `TestRunGarbageKeysFailsBatchKeepsOriginal` (item with keys `""`/`"id}:18,"` like the real failure → `FailedBatches==1`, originals kept, no panic), `TestRunEmptyTextKeepsOriginal`, `TestRunTemperatureRisesOnRetry` (assert 0.1, 0.4, 0.7), `TestRunUsesCachedBatch` (batch in `done` → chat not called), `TestRunCancel` (context canceled mid-run → returns `context.Canceled`), `TestRunNewlineInReplyFailsBatch`, `TestBuildUserFormat`.
- [ ] **Step 3: Run** `go test ./internal/proofread/ -run 'Run|BuildUser'` — expect FAIL.
- [ ] **Step 4: Implement** `Run` following the reference script: per batch up to `Retries` attempts; parse `{"items":[{"id":N,"text":"..."}]}` tolerantly (any decode or missing-key problem counts as a failed attempt, never a panic); require exact id-set equality; text with a newline is a failed attempt; after the final attempt, try `SplitSize` groups; still failing → `FailedBatches++`, originals kept. After a batch succeeds, accept an edit only if `Similarity(old,new) >= 1-MaxChange`, else `Rejected++`; count `Changed` for accepted differing edits. Call `onProgress` after each batch. Never log or return text.
- [ ] **Step 5: Run** — expect PASS.
- [ ] **Step 6: Commit** `feat(proofread): batch engine with safeguards`.

---

### Task 4: File-level API and cache

**Files:**
- Create: `internal/proofread/file.go`
- Test: `internal/proofread/file_test.go`

**Interfaces:**
- Consumes: `ParseSRT`, `WriteSRT`, `Run`, `ChatFunc`.
- Produces:
  - `type Params struct { Model string }`
  - `func ProofreadFile(ctx context.Context, chat ChatFunc, p Params, inPath, outPath string, onProgress func(done, total int)) (Stats, error)` — B: reads `inPath`, uses sidecar `outPath+".cache.json"` keyed by `sha256(input bytes)+Model+PromptVersion` (ignored when the key differs), writes `outPath` atomically via `atomicfile.Write`, deletes the sidecar only when `FailedBatches==0`; returns error and writes nothing when every batch failed
  - `func ProofreadSRTBytes(ctx context.Context, chat ChatFunc, src []byte, onProgress func(done, total int)) ([]byte, Stats, error)` — A: no cache, same engine, returns new SRT bytes with only changed cues rewritten as one line; unchanged cues keep their original `Lines`

- [ ] **Step 1: Failing tests:** `TestProofreadFileWritesFixedAndLeavesInput`, `TestProofreadFileAllBatchesFailWritesNothing`, `TestProofreadFilePartialKeepsCacheAndRerunRedoesOnlyFailed` (second run with a working chat calls chat only for the failed batch), `TestCacheIgnoredWhenModelChanges`, `TestProofreadSRTBytesKeepsUnchangedMultiLineCue`, `TestProofreadFileJapanesePath` (temp dir with a Japanese name containing `・`).
- [ ] **Step 2: Run** `go test ./internal/proofread/` — expect FAIL on these.
- [ ] **Step 3: Implement** the two functions as described.
- [ ] **Step 4: Run** `go test ./internal/proofread/` — expect PASS; `go vet ./internal/proofread/`.
- [ ] **Step 5: Commit** `feat(proofread): file-level proofreading with resume cache`.

---

### Task 5: Settings, config, Ollama endpoints

**Files:**
- Modify: `internal/settings/settings.go` (`Paths`: add `OllamaURL`, `OllamaModel`, `OllamaKeyEnv`, JSON tags `ollamaUrl`, `ollamaModel`, `ollamaKeyEnv`, `omitempty`), `internal/config/config.go`, `internal/httpapi/settings_handlers.go`, `internal/httpapi/router.go`
- Create: `internal/httpapi/ollama_handlers.go`
- Test: `internal/settings/settings_test.go`, `internal/config/config_test.go`, `internal/httpapi/settings_handlers_test.go`, `internal/httpapi/ollama_handlers_test.go`

**Interfaces:**
- Produces:
  - `func (c *Config) EffectiveOllamaURL() string` (default `http://localhost:11434`), `EffectiveOllamaModel() string`, `EffectiveOllamaAPIKey() string` (reads the env var named by `OllamaKeyEnv`; `""` if unset)
  - `GET /api/settings` response gains `ollamaUrl`, `ollamaModel`, `ollamaKeyEnv`, `ollamaUrlDefault`; `PUT` accepts the three as `*string` (URL validated: `http`/`https` scheme and non-empty host, else 400)
  - `GET /api/ollama/models` → `{"reachable": bool, "models": []string, "error": "..."}` (200 even when unreachable)
  - `func (s *Server) newProofreadClient() *proofread.Client` (builds from the effective settings)

- [ ] **Step 1: Failing tests:** `TestSettingsRoundTripOllamaFields`, `TestEffectiveOllamaURLDefault`, `TestPutSettingsOllamaTriState` (absent leaves, `""` clears, value stores), `TestPutSettingsRejectsBadOllamaURL` (`ftp://x`, `javascript:1`, `""` host → 400), `TestOllamaModelsEndpointReachable` / `...Unreachable` (fake server and a closed port).
- [ ] **Step 2: Run** `go test ./internal/settings/ ./internal/config/ ./internal/httpapi/ -run 'Ollama'` — expect FAIL.
- [ ] **Step 3: Implement** following the existing `applyPath` tri-state pattern (add an `applyString` variant with a validate func).
- [ ] **Step 4: Run** the same command — expect PASS; then `go test ./...`.
- [ ] **Step 5: Commit** `feat: Ollama settings and model listing endpoint`.

---

### Task 6: Job model — status, kinds, stage, cancel semantics

**Files:**
- Modify: `internal/job/job.go`, `internal/job/queue.go`, `internal/job/outputpath.go`
- Test: `internal/job/queue_test.go`, `internal/job/outputpath_test.go`, `internal/job/job_test.go`

**Interfaces:**
- Produces:
  - `StatusProofreading Status = "proofreading"` (non-terminal)
  - `type Kind string; const (KindTranscribe Kind = "transcribe"; KindProofread Kind = "proofread")`
  - `Request` gains `Kind Kind` (json `kind,omitempty`; empty means transcribe), `Proofread bool` (A switch, json `proofread,omitempty`), `InputPath string` (B input, json `inputPath,omitempty`)
  - `func OutputPath(req Request) string` — transcribe: `OutputPrefix(req)+".srt"`; proofread: `InputPath` with `.srt` replaced by `.fixed.srt`
  - `Pipeline` gains `ProofreadBytes func(ctx context.Context, src []byte, onProgress func(done, total int)) ([]byte, string, error)` (returns new bytes and a numeric summary string) and `ProofreadFile func(ctx context.Context, inPath, outPath string, onProgress func(done, total int)) (string, error)`
  - Duplicate-target check (`Submit` and the handler) compares `OutputPath` of unfinished jobs and also treats an unfinished job's `InputPath` as busy for a B submission targeting the same output

- [ ] **Step 1: Failing tests** with fake pipeline funcs:
  - `TestProofreadStageRunsAfterTranscriptionAndDeliversProofread` (A: delivered file equals the fake's output; statuses seen include `proofreading` between `transcribing` and `done`)
  - `TestProofreadFailureDeliversCleanedSubtitleWithWarning` (A: fake returns error → file delivered unchanged, job `done`, `Message` contains "proofreading skipped")
  - `TestCancelDuringTranscriptionDeliversNothing`
  - `TestCancelDuringProofreadingDeliversCleanedSubtitle` (job `canceled`, file exists with the cleaned content, `Message` says proofreading was canceled and the un-proofread subtitle was saved)
  - `TestProofreadJobWritesFixedAndNeverTouchesInput`
  - `TestProofreadJobAllFailedMarksFailedWritesNothing`
  - `TestProofreadJobCancelWritesNothing`
  - `TestOutputPathProofread` (`X.srt` → `X.fixed.srt`; Japanese name with `・`)
  - `TestDuplicateTargetIncludesProofreadOutputs`
  - `TestMessageNeverContainsSubtitleText` (fake returns text; message/error contain only digits and fixed words)
- [ ] **Step 2: Run** `go test ./internal/job/` — expect FAIL.
- [ ] **Step 3: Implement.** In `process`: after `PostProcess`, if `Request.Proofread` and `Pipeline.ProofreadBytes != nil`: set status `proofreading`, read `scratchSRT`, call it with progress mapped to `Percent` (stage message "Proofreading N/M"); on success rewrite the scratch file; on non-cancel error keep the cleaned file and set the warning message after delivery; on `ctx.Err() != nil` deliver the cleaned file using a non-canceled path (`deliverSubtitle` does not use ctx), then publish `canceled` (reuse the existing canceled publication helper) with the message. Add `processProofread(j)` for `KindProofread` (dispatch at the top of `process`): `ProofreadFile` with `OutputPath`, no scratch files; cancel or total failure writes nothing. Done transition and `done` event payload stay `{"srtPath": ...}`.
- [ ] **Step 4: Run** `go test ./internal/job/ -race` if gcc is available, else `go test ./internal/job/` — expect PASS.
- [ ] **Step 5: Commit** `feat(job): proofreading stage, proofread job kind, cancel semantics`.

---

### Task 7: HTTP API — submit switch, B endpoint, pre-flight, `.srt` browsing

**Files:**
- Modify: `internal/fsbrowse/fsbrowse.go`, `internal/httpapi/job_handlers.go`, `internal/httpapi/browse_handlers.go`, `internal/httpapi/router.go`
- Test: `internal/fsbrowse/fsbrowse_test.go`, `internal/httpapi/create_job_test.go`, `internal/httpapi/proofread_handlers_test.go`

**Interfaces:**
- Consumes: `Server.newProofreadClient`, `Client.CheckModel`, `job.KindProofread`, `job.OutputPath`.
- Produces:
  - `fsbrowse.IsSRTFile(path string) bool`; `fsbrowse.ValidateSRTFile(p string) (string, error)` (same hardening as `ValidateMediaFile`)
  - Browse `kind=srt` lists directories plus `.srt` files tagged `"subtitle"`
  - `createJobRequest` gains `Proofread bool` (`proofread,omitempty`); rejected (400) unless `language == "ja"`
  - `POST /api/proofread` body `{"srtPath": string}` → same response shape as create job; 400 for non-`.srt`, for `*.fixed.srt`, or a missing file; 409 duplicate/busy; 400 with a clear message when Ollama is unreachable or the model is not installed (pre-flight runs before `Submit` in both entry points)

- [ ] **Step 1: Failing tests:** `TestCreateJobProofreadRequiresJapanese`, `TestCreateJobProofreadPreflightOllamaDown` (4xx, `Queue` has no new job), `TestCreateJobProofreadPreflightModelMissing`, `TestProofreadEndpointRejectsFixedInput`, `TestProofreadEndpointRejectsNonSRT`, `TestProofreadEndpointConflictWhenOutputBusy`, `TestProofreadEndpointOK` (fake Ollama; job kind `proofread`), `TestBrowseSRTKind`, `TestValidateSRTFile` (UNC, ADS and device names rejected like media files).
- [ ] **Step 2: Run** `go test ./internal/fsbrowse/ ./internal/httpapi/` — expect FAIL.
- [ ] **Step 3: Implement** reusing `listFiltered`, `validateFile`; the pre-flight is a small shared helper `s.preflightOllama(ctx) error` returning user-readable messages (no stack, no body text).
- [ ] **Step 4: Run** `go test ./...` — expect PASS.
- [ ] **Step 5: Commit** `feat(httpapi): proofread submit switch, standalone endpoint, pre-flight`.

---

### Task 8: Wiring

**Files:**
- Modify: `internal/appserver/appserver.go`
- Test: `internal/appserver/appserver_test.go`

**Interfaces:**
- Consumes: Task 4 functions, Task 5 `Effective*` methods, Task 6 `Pipeline` fields.
- Produces: `Pipeline.ProofreadBytes` and `Pipeline.ProofreadFile` closures that build a fresh `proofread.Client` from `cfg.Effective*` on every call (so a Settings change applies to the next job), pass `client.Chat` as the `ChatFunc`, and return the numeric summary string `"cues=N changed=N rejected=N failedBatches=N"`.

- [ ] **Step 1: Failing test:** `TestPipelineProofreadReadsSettingsPerCall` (change `OllamaModel` in settings between two calls against a fake server; second request carries the new model).
- [ ] **Step 2: Run** `go test ./internal/appserver/` — expect FAIL.
- [ ] **Step 3: Implement** the closures; log only the summary (`slog.Info`).
- [ ] **Step 4: Run** `go test ./...` and `go vet ./...` — expect PASS.
- [ ] **Step 5: Commit** `feat(appserver): wire proofreading into the pipeline`.

---

### Task 9: Frontend

**Files:**
- Modify: `web/src/jobStatus.ts`, `web/src/api.ts`, `web/src/components/jobConfigPanel.ts`, `web/src/components/settingsPanel.ts`, `web/src/components/directoryBrowser.ts`, `web/src/components/progressPanel.ts`, `web/src/components/jobHistory.ts`, `web/src/styles.css`
- Create: `web/src/components/proofread.ts` (pure helpers)
- Test: `web/src/jobStatus.test.ts` (new), `web/src/api.test.ts`, `web/src/components/proofread.test.ts`, `web/src/jobStream.test.ts`

**Interfaces:**
- Consumes: API shapes from Tasks 5–7.
- Produces:
  - `JobStatus` gains `'proofreading'` (label `Proofreading`); `isTerminalStatus` unchanged; `jobStream.ts` validators accept it
  - `api.ts`: `SettingsPaths` + `UpdateSettingsRequest` gain `ollamaUrl`, `ollamaModel`, `ollamaKeyEnv`; `CreateJobRequest` gains `proofread?: boolean`; `JobRequestView` gains `kind?`, `inputPath?`; `api.ollamaModels(): Promise<{reachable: boolean; models: string[]; error?: string}>`; `api.proofread(srtPath: string): Promise<CreateJobResponse>`
  - `proofread.ts`: `canOfferProofread(language: string): boolean` (true only for `ja`); `isFixedSrt(name: string): boolean`; `proofreadLabel(job): string`

- [ ] **Step 1: Failing tests:** `proofreading is a known non-terminal status`, `canOfferProofread only for ja`, `isFixedSrt detects .fixed.srt case-insensitively`, `jobStream accepts a proofreading progress event`, `api.proofread posts JSON to /api/proofread`.
- [ ] **Step 2: Run** `cd web && bun run test` — expect FAIL on these.
- [ ] **Step 3: Implement the UI:** job config panel: "Proofread with LLM after transcription" checkbox shown only while language is `ja` (hidden and unchecked otherwise); settings panel: Ollama URL, model (dropdown from `api.ollamaModels()`, text fallback when unreachable), API-key env var name, saved through the existing Save/Reset buttons; file browser: a mode switch "Media / Subtitles" — in Subtitles mode (`browse(path, 'srt')`) `.srt` rows are selectable and a "Proofread" button submits one `api.proofread` per selected file (skipping `*.fixed.srt` with a visible note), opening a Progress tab for each; progress/history show the `Proofreading` label and "Proofreading N/M" message.
- [ ] **Step 4: Run** `cd web && bun run test && bun run typecheck && bun run build` — expect PASS.
- [ ] **Step 5: Manual check** with `go run ./cmd/dev` and Ollama running: submit a B job on a copy of a real `.srt`; confirm the tab shows `Proofreading N/M` then `Done` and a `.fixed.srt` appears; submit an A job with the switch on a short clip; confirm the delivered `.srt` and the stage shown. (Record in the commit message that this manual check was done.)
- [ ] **Step 6: Commit** `feat(web): proofreading switch, subtitle browsing mode, Ollama settings`.

---

### Task 10: Documentation and full verification

**Files:**
- Modify: `CLAUDE.md` (new `internal/proofread` section, job stage/kind notes, settings fields), `README.md`, `README.zh-CN.md` (feature, Ollama setup, the `OLLAMA_MODELS` note that models live where the user's Ollama server stores them)

- [ ] **Step 1:** Update the three documents; keep the style of the existing sections.
- [ ] **Step 2:** Run `powershell -File scripts/build.ps1` — expect exit code 0 (gofmt, tidy, vet, tests, frontend build).
- [ ] **Step 3:** Run `git status` — expect only intended files (no `settings.json`, no `.cache.json`).
- [ ] **Step 4: Commit** `docs: proofreading feature`.

## Self-Review

- **Spec coverage:** A (Tasks 6, 7, 9), B (Tasks 4, 6, 7, 9), settings and model list (5, 9), pre-flight (7), safeguards and cache (3, 4), cancel/failure/threshold rules (6), B output rules and `.fixed.srt` rejection (6, 7), language gate (7, 9), reference script copy (3), docs (10). GPU-memory note needs no code.
- **Type consistency:** `Cue`/`File` (Task 1) used in Tasks 3–4; `ChatFunc` (Task 3) consumed in 4 and 8; `Pipeline.ProofreadBytes/ProofreadFile` (Task 6) produced by 8; `Client.CheckModel` (Task 2) used in 7; `job.OutputPath` (Task 6) used in 7.
- **Proportion:** code blocks are signatures and test names only; bodies are left to the implementer except where the reference script fixes them.
