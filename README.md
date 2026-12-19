English | [简体中文](README.zh-CN.md)

# faster-whisper-gui

A local, single-user subtitle transcription tool: Go backend + Vite/TypeScript frontend, using whisper.cpp to transcribe video or audio files into SRT subtitles, saved next to each source file by default.

## Prerequisites

To build from source you need **Go 1.25+** and **[bun](https://bun.sh)** (the frontend's package manager, not npm), on Windows. To just run a built `faster-whisper-gui.exe`, neither is needed — only the three items below.

1. **whisper.cpp (CUDA build)**: download `whisper-cublas-<cuda-version>-bin-x64.zip` from the [whisper.cpp releases](https://github.com/ggml-org/whisper.cpp/releases) page (requires a matching NVIDIA CUDA driver already installed), then unzip `whisper-cli.exe` and its DLLs (`ggml*.dll`, `whisper.dll`, `ggml-cuda.dll`, and the CUDA runtime DLLs) into `bin/whisper/`.
2. **ffmpeg**: download a Windows build of ffmpeg (including `ffmpeg.exe` + `ffprobe.exe`) into `bin/ffmpeg/`.
3. **Model files**: download at least one `ggml-*.bin` model (e.g. `ggml-small.bin`) into `models/`.

Once done, the layout looks roughly like:

```
bin/whisper/whisper-cli.exe
bin/whisper/*.dll
bin/ffmpeg/ffmpeg.exe
bin/ffmpeg/ffprobe.exe
models/ggml-small.bin
```

`bin/`, `models/`, and `tmp/` are not shipped with the repo (see `.gitignore`) — they're created automatically as empty directories the first time the server starts.

If ffmpeg, whisper-cli, or your models already live elsewhere and you'd rather not copy them into this program's own folder, you don't have to use the layout above at all — open the web UI and set each path individually in the **Environment Settings** panel (browse the local disk with the "Browse" button, or type a full path directly). You can also set a default directory to open the media picker in. Saved overrides persist across restarts (in `settings.json` next to the executable); anything left unset keeps using the conventional directory above as its default.

## Build

```bash
cd web
bun install
bun run build
cd ..
go build ./cmd/server
```

`bun run build` outputs the frontend build to `internal/webui/dist/`, which Go embeds into the final single executable via `go:embed` — so the frontend must be built before `go build`.

## Run

```bash
./server.exe
```

Listens on `http://127.0.0.1:8080` by default (loopback only, never exposed to the network) — open it in a browser to use the tool. Optional flags:

- `-addr <host:port>`: override the listen address
- `-root <dir>`: override the directory containing `bin/`, `models/`, `tmp/` (defaults to the executable's own directory)

## Usage

1. **Select Media** — browse to one or more video or audio files and check the box next to each one you want transcribed. The sort buttons above the list (Name / Type / Modified / Created / Size, click again to reverse; folders always stay first) remember your choice across reloads. Selections persist as you navigate between folders. The path field above the file list also accepts typed or pasted paths (e.g. Explorer's "Copy as path") — paste a folder to jump straight there, or a file to jump to its containing folder.
2. **Transcription Settings** — pick a model and language once; this configuration is shared by every checked file in the batch (there's no per-file config). Choose the default "same directory as the source file" output, or a custom output directory. Click **Start Transcription** to queue a job for each checked file.
3. **Progress** — each running or finished job gets its own tab, so you can watch several files' transcriptions at a glance. Jobs still process one at a time under the hood (see [Architecture](#architecture-at-a-glance)); background tabs keep updating live even while you're looking at a different one. Once a job is done, use **Save** to copy that job's `.srt` to another folder, or **Save All Completed** to copy every finished job's `.srt` in the batch to one folder in one click — this is purely an extra copy, the original `.srt` next to the source file (or in your chosen output directory) is written the moment the job finishes either way.
4. **Job History** — every job ever run this session, click one to reopen (or jump back to) its Progress tab.

## LLM subtitle proofreading (optional)

Whisper's Japanese output has recognition errors (homophones, wrong kanji conversions, particles). This tool can send the subtitle text to a local LLM through [Ollama](https://ollama.com) that fixes only those errors — no Python needed.

**What it does and does not do.** It only corrects text errors in the transcript. It never changes timings, the number of cues or their order, and since the model cannot hear the audio it cannot recover words Whisper missed. Edits that change a cue too much are rejected and the original text is kept. Only Japanese is supported.

**Setup**

1. Install Ollama and pull a Japanese-capable model, for example `ollama pull qwen2.5:14b`.
2. In the **Settings** panel, under *LLM Proofreading (Ollama)*, choose the model from the dropdown (it lists the models Ollama reports as installed; if Ollama can't be reached you can type the name). The base URL defaults to `http://localhost:11434`. The optional *API key environment variable* field takes the **name** of an environment variable holding an API key, for talking to an OpenAI-compatible endpoint — the key itself is never stored.
3. Where Ollama keeps its models is controlled by the `OLLAMA_MODELS` environment variable of the Ollama **server** process, not of this tool: set it before starting `ollama serve` (or restart Ollama after setting it), otherwise the models may end up on the C: drive.

Ollama may keep the model loaded for a few minutes after proofreading, so it can still occupy GPU memory when the next transcription starts; proofreading and transcription themselves never run at the same time (they share the same one-job-at-a-time queue).

**Extra proofreading rules (optional).** The *Extra proofreading rules* box in the same Settings group takes your own instructions, one per line, for example `Always write person names in hiragana`. They are added to the instructions sent to the model for every proofread, in both modes below. Up to 2000 bytes (Japanese characters take 3 bytes each); leave it empty for none. Changing the rules means an earlier partial `.fixed.srt.cache.json` is not reused. The model may not follow every rule, and the built-in safeguards still reject edits that change a cue too much.

**Mode A — proofread right after transcription.** Set the language to Japanese and tick *Proofread with LLM after transcription*. The proofread subtitle is saved as `<name>.srt`; the raw Whisper output is **not** kept as a separate copy. Whether Ollama is reachable and the model installed is checked when you start the job, so a problem shows up immediately rather than after a long transcription. If proofreading fails or Ollama is unreachable, the cleaned transcript is still saved and the job finishes with a note that proofreading was skipped. If you cancel while it is proofreading, the un-proofread subtitle is still saved (canceling during transcription saves nothing, as before).

**Mode B — proofread an existing `.srt`.** In the file browser switch from **Media** to **Subtitles**, check one or more `.srt` files and click **Proofread**. The result is written next to the input as `<name>.fixed.srt`; the input is never overwritten (an existing `.fixed.srt` is replaced, and `.fixed.srt` files themselves are not proofread again). If some batches fail, the file is still written with those parts unchanged; submitting the same input again redoes only the failed batches (progress is kept in a `<name>.fixed.srt.cache.json` file next to the output, which disappears once everything succeeded). If every batch fails, nothing is written.

Because mode A keeps no raw copy, try mode B on a few files first and compare the result with the original before relying on mode A. **Known limitation:** apart from the built-in safeguards, the quality of the LLM's edits has not been evaluated — check them yourself.

## Development

Start both the Go backend and the Vite frontend dev server with a single command (run from the repository root):

```bash
go run ./cmd/dev
```

Log lines are prefixed `[go]` for the backend and `[vite]` for the frontend. Open the URL Vite prints (usually `http://localhost:5173`) — it proxies `/api` requests to the Go backend (see `web/vite.config.ts`) and gives you HMR. Hitting the Go backend's own port directly serves whatever was embedded by the last `bun run build`, not your live frontend source. `Ctrl+C` shuts both down gracefully (`http.Server.Shutdown` for Go; the Vite subprocess tree — including any children bun/vite spawn — is cleaned up via a Windows Job Object).

`cmd/dev` accepts the same `-addr`/`-root` flags as `cmd/server`. If you override the backend port with `-addr`, Vite's proxy target follows automatically via the `FASTER_WHISPER_GUI_BACKEND_ADDR` environment variable — no need to edit `vite.config.ts` by hand.

You can still run the two halves manually in separate terminals if you prefer (`cmd/dev` is just these two commands wired together):

```bash
# terminal 1 (run from the repo root; -root is required under `go run`, see below)
go run ./cmd/server -root .
# terminal 2
cd web && bun run dev
```

### Troubleshooting: "Environment check failed — ffmpeg/whisper-cli: ... go-build ... cannot find the file specified"

`-root` defaults to the executable's own directory. Under `go run`, the executable is compiled into a temporary directory (`%LOCALAPPDATA%\go-build\...`), so the app looks for `bin\ffmpeg\ffmpeg.exe` and `bin\whisper\whisper-cli.exe` there and can't find them. Fix it with one of:

- Use `go run ./cmd/dev` from the repo root (it defaults `-root` to the current directory).
- Pass the root explicitly: `go run ./cmd/server -root <repo-root>`.
- Build first (`go build ./cmd/server`) and run the `.exe` from a directory containing `bin\` and `models\`.

Also make sure `bin\ffmpeg\` and `bin\whisper\` actually contain the binaries — those directories are gitignored and must be populated by hand (see [Prerequisites](#prerequisites)).

## Testing

```bash
go test ./...                    # backend
cd web && bun run test           # frontend (vitest)
powershell -File scripts/build.ps1   # everything: frontend tests+build, go vet/test, single-exe build
```

CI (`.github/workflows/ci.yml`) runs the same steps on Windows, including `go test -race`.

## Architecture at a glance

- **Transcription engine**: whisper.cpp, invoked as a subprocess (`whisper-cli.exe`) rather than Python's faster-whisper — a local single-user Go tool doesn't need a Python/CUDA userland to install.
- **Media selection**: a server-side file browser (`GET /api/browse`), because a browser's native file picker/drag-and-drop can't hand back an absolute local path, and saving next to the source file by default requires that absolute path.
- **Batch jobs, serial execution**: you can check and start several video/audio files at once, sharing one model/language/output config, but they're queued and run one at a time — a single GPU can't usefully run concurrent whisper-cli processes. The Progress panel's tabs just let you monitor several jobs' states side by side, not run them in parallel.
- **Progress reporting**: SSE — one shared stream for every open job (`GET /api/events`, so many Progress tabs don't exhaust the browser's connection limit; `GET /api/jobs/{id}/events` still serves a single job) — primarily derived from whisper-cli's own per-segment timestamps, supplemented by its built-in percentage output.
- **Save is additive**: the `.srt` is always written to its real destination the moment a job finishes, exactly as before; "Save"/"Save All Completed" (`POST /api/jobs/{id}/export`) just copies an already-finished job's `.srt` to a second location on demand.
- **Process robustness**: ffmpeg/whisper-cli subprocesses are managed through a Windows Job Object, so canceling a job (queued or running) or the server itself crashing never leaves an orphaned process behind.
- **Local-only by design**: the server only listens on loopback, rejects requests with a non-loopback `Host`/`Origin` (DNS rebinding, cross-site POSTs), requires a per-run secret token (injected into the page it serves) on every `/api` call, sends a same-origin-only CSP, and refuses UNC/device paths — the API can browse your disk and point the app at executables, so it must not be reachable from a web page you happen to visit.
- See `CLAUDE.md` for the full design rationale behind each of these, and [`docs/go-vs-python-whisper.md`](docs/go-vs-python-whisper.md) for why this is Go + whisper.cpp rather than Python + faster-whisper.

## Known limitations

- Job history is in-memory only and is lost on restart; at most the 200 most recent jobs are kept, and at most 64 jobs can be waiting at once.
- Model/binary files must be downloaded and placed manually — no auto-download.
- Only CPU + NVIDIA CUDA are covered; AMD/Intel Vulkan builds are out of scope.
- LLM proofreading is Japanese only and needs a separately installed Ollama (or OpenAI-compatible) server; the quality of its edits has not been evaluated beyond the built-in safeguards.
- Windows only.
