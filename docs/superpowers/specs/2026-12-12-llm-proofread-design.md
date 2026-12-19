# LLM subtitle proofreading — design

Date: 2026-12-12 · Status: draft, awaiting approval

## 1. Intent and why

Whisper's Japanese output has recognition errors (homophones, wrong kanji
conversions, particles). Today the user fixes them outside this tool: a Python
script (`proofread_srt.py`, kept under `~/.claude/skills/whisper-srt-fix/`)
sends the subtitle text to a local Ollama model (Qwen2.5:14b on an RTX 3090)
that corrects only those errors. The user wants this step inside
faster-whisper-gui so a subtitle that came out inaccurate can be improved in the
same tool, with the same queue, progress and cancel, and without Python.

The LLM only edits text. It cannot hear audio, so it cannot recover words Whisper
missed, and it never changes timings.

## 2. Goals

- **A. Proofread after transcription:** an optional per-job switch. When on, the
  job runs a `proofreading` stage after transcription and cleanup, before the
  subtitle is delivered next to the media.
- **B. Proofread an existing SRT:** pick `.srt` files in the file browser and
  submit them as proofreading jobs through the same queue.
- Everything ships in the single Windows `.exe`; no Python, no new runtime
  dependency.
- Whisper and the LLM never run at the same time (one job at a time, as today).
  The model may stay resident in Ollama afterwards; see "GPU memory" in §7.

## 3. Non-goals

- No translation, no rewording, no punctuation or style "improvement".
- No cloud-model integration beyond an OpenAI-compatible endpoint the user
  points at (Ollama is the supported and tested target).
- No downloading or managing Ollama models from this tool.
- No proofreading for languages other than Japanese in this version.
- Jobs are still not persisted across restarts.

## 4. Anti-goals (failure even if it "works")

- The LLM silently rewrites what was said: the existing safeguards must be kept
  (reject an edit whose similarity to the original drops below `1 - maxChange`,
  default 0.5; keep the original on any batch whose reply cannot be matched).
- A job waits minutes for transcription and only then discovers Ollama is not
  running.
- An existing user subtitle is overwritten by mode B.
- Cue timings, cue count or cue order change.

## 5. Constraints

- Follow the project's conventions in `CLAUDE.md`: new logic in `internal/`,
  injected function fields for testability (like `Pipeline.ExtractAudio`),
  Windows only, loopback-only server, JSON-only state-changing requests,
  `*string` fields for settings, `atomicfile` for writes, paths validated through
  `fsbrowse`.
- Outbound HTTP to the Ollama address is new for this project. The inbound
  `hostGuard`/token protections are unaffected, but the Ollama address must be
  validated (http/https URL; the user decides the host, default is loopback).
- Japanese file names must keep working (see the ANSI-code-page notes in
  `CLAUDE.md`): this feature reads/writes SRT in Go, not through whisper-cli.
- `go vet`, `gofmt`, `go test` and the frontend tests must stay green
  (`scripts/build.ps1`).

## 6. Approaches considered

1. **Go-native `internal/proofread` wired into the job queue (chosen).** A and B
   are two entry points to the same stage, reusing the queue's single worker,
   SSE progress, cancel and pause hold. Costs: touches queue, job types, API and
   frontend.
2. **Independent feature outside the queue.** Own endpoint, progress and cancel.
   Less queue change, but duplicates plumbing, lets proofreading overlap
   transcription on the GPU, and makes A look "done" before it is.
3. **Shell out to the existing Python script.** Fastest, but needs Python and
   the script lives outside the repo. Rejected: contradicts the single-exe
   principle.

The user chose approach 1.

## 7. Decisions

Made by the user:

- Both A and B are required.
- Approach 1.
- **A writes the proofread subtitle directly as `<name>.srt`; the raw Whisper
  output is not kept.**

My calls (flag any you disagree with):

- **B writes `<name>.fixed.srt`** next to the input and never overwrites the
  input `.srt`. If `<name>.fixed.srt` already exists it is replaced atomically
  (it is this tool's own output).
- **Because A keeps no raw copy, A must not lose the subtitle on failure.** If
  proofreading fails or is canceled after transcription finished, the job still
  delivers the cleaned (un-proofread) subtitle as `<name>.srt`. (Cancel is
  different: see "Cancel" below.) If Ollama is unreachable or fails for every batch,
  the job ends `done` with a visible warning that proofreading was skipped,
  rather than `failed`. For B, total failure ends the job `failed` and writes
  nothing.
- **Pre-flight check at submit time:** when proofreading is requested, the
  handler probes Ollama (reachable, chosen model installed) and returns a clear
  error before enqueueing, in the same place the other fail-fast validations
  live (`handleCreateJob`).
- **Settings:** three new fields in `settings.json`, following the `*string`
  tri-state pattern: Ollama base URL (default `http://localhost:11434`), model
  name, and optionally the name of an environment variable holding an API key.
  The model field is a dropdown filled from Ollama's installed-model list, with
  a manual-entry fallback.
- **Language gate:** the "proofread after transcription" switch is offered only
  when the job language is `ja`; B proofreads Japanese only. The prompt stays
  Japanese.
- **Algorithm is ported from `proofread_srt.py`:** batches of 30 cues, 3 cues of
  read-only context each side, JSON reply `{"items":[{"id":N,"text":"..."}]}`,
  temperature 0.1, retries on id mismatch, max-change similarity rejection. Both
  tunables (`maxChange`, batch size) are constants, not settings, like
  `MaxRepeat`.
- **Resume cache:** B keeps a cache so re-running after a crash only redoes
  failed batches (sidecar file next to the output, removed on success). For A the
  work happens in `tmp/`, so no sidecar is needed.
- **Progress:** the `proofreading` stage reports `done batches / total batches`
  through the existing progress event. The pause button applies only to a
  transcribing job and is not offered during proofreading (there is no
  subprocess to freeze); cancel works.
- **Result summary:** the job's final message carries the numbers only (cues,
  changed, rejected, failed batches). Subtitle text is never logged or echoed.

### Calls added after the builder check (all mine, flag any you disagree with)

- **Algorithm source of truth.** The prototype lives outside the repo, so the
  implementation commit copies it to `docs/superpowers/specs/reference/proofread_srt.py`
  and treats it as the behavioural reference (system prompt, user-message
  format). The similarity metric is `difflib.SequenceMatcher` ratio on
  characters, implemented over runes in Go; `retries = 3`; a reply is "unmatched"
  unless its set of ids equals exactly the batch's ids and every item has `id`
  and `text`.
- **Malformed replies (found in the prototype).** One real batch failed every
  retry because the model emitted an item with garbage keys instead of
  `id`/`text`; identical retries at temperature 0.1 repeat it. So retries raise
  the temperature each time (0.1, 0.4, 0.7), and a batch that still fails is
  split into groups of 10 and retried (all-or-nothing per batch) before it is
  given up and its original text kept.
- **API.** Chat goes through `/v1/chat/completions` with `response_format:
  json_object` (works with any OpenAI-compatible endpoint, matches the
  prototype). Model listing and the "model installed" pre-flight use Ollama's
  native `/api/tags`; if that is unavailable the pre-flight degrades to
  "reachable" and the model name is typed by hand.
- **Cancel (revised after review).** Transcription is the expensive part
  (minutes to tens of minutes of GPU time) and there is no raw copy, so a cancel
  must not throw it away. Cancel *during transcription* behaves as today: job
  `canceled`, nothing delivered. Cancel *during proofreading* ends the job
  `canceled` **but still delivers the cleaned, un-proofread subtitle as
  `<name>.srt`**, and the job's message says proofreading was canceled and the
  un-proofread subtitle was saved. Cancel during proofreading in mode B writes
  nothing (there is no expensive prior stage; the input already exists).
  The previous bullet's "never to cancel" no longer holds.
- **Warnings** travel in the job's existing `message` field; no new API field.
- **Thresholds.** Partial batch failure: job `done`, failed batches keep their
  original text, counts in the summary. A: unreachable or every batch failed →
  `done` + warning, cleaned subtitle delivered. B: every batch failed → `failed`,
  nothing written; some failed → `done`, `.fixed.srt` written, sidecar cache kept
  so resubmitting the same input redoes only the failed batches. The cache is
  keyed by input content hash + model + prompt version, and ignored when any of
  them differ.
- **B output path.** B always writes next to its input (custom output-directory
  mode does not apply). An input already named `*.fixed.srt` is rejected with a
  clear message. The duplicate-target check also treats a B job's input as busy
  while any unfinished job writes that path.
- **GPU memory.** Ollama keeps the model loaded for its own `keep_alive`
  (default 5 min), so it may still be resident when the next transcription
  starts. No `keep_alive` override; on a 24 GB card Whisper large-v3 plus a 14B
  Q4 model fit together. The goal in §2 is therefore "never run at the same
  time", not "never co-resident".

## 8. Shape of the change (what to touch, not how)

- `internal/proofread` (new): SRT parse/write (or reuse what exists in
  `internal/subtitle`), OpenAI-compatible chat client, batching and safeguards,
  pure functions separated for tests, HTTP client injectable.
- `internal/job`: `proofreading` status; a request flag for A; a job kind for B
  whose input is an `.srt`; the stage inserted into `process` between
  `PostProcess` and `deliverSubtitle`; output path rules for B.
- `internal/settings` / `internal/config` / `internal/httpapi`: new settings
  fields and handlers; a way to list installed Ollama models; the pre-flight
  check; the new request fields validated in `handleCreateJob`.
- `internal/appserver`: wires the real proofreader like the other injected
  functions.
- `web/`: the A switch in the job config panel (shown for `ja`), Ollama fields in
  the settings panel, `.srt` files shown and selectable in the file browser with
  a "Proofread" action for B, the new stage in the progress panel and history,
  API types kept in sync with Go.
- Docs: update `CLAUDE.md` and both READMEs.

## 9. Left to the builder

- Exact names of types, endpoints and status strings, as long as they follow the
  surrounding conventions.
- Whether to reuse `internal/subtitle`'s SRT parsing or add a small parser.
- How the file browser distinguishes "media to transcribe" from "SRT to
  proofread" (separate mode toggle vs mixed listing), within the constraint that
  both can be selected without confusion.
- Test strategy: fake Ollama HTTP server in Go tests; vitest for the pure
  frontend parts.

## 10. Verified so far

The prototype script ran once on a real 1000-cue Japanese subtitle with
`qwen2.5:14b`: 73 cues changed, 9 edits rejected by the similarity guard, 5
batches failed (original text kept; cause found and fixed, see §7), and the
output passed the structural check (1000 cues, 0 errors). The quality of the edits has not been
judged by anyone yet; that is the main open risk of the feature. A before/after
file of the changed cues exists for the user to spot-check before the build
starts.

Suggested rollout (not a design change): because A keeps no raw copy, use mode B
(`.fixed.srt`, input untouched) on the first few videos and compare; switch to A
for day-to-day use once the edits prove trustworthy.
