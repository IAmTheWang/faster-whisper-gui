[English](README.md) | 简体中文

# faster-whisper-gui

本机单用户的字幕转录工具：Go 后端 + Vite/TypeScript 前端，用 whisper.cpp 把视频或音频文件转录成 SRT 字幕，默认保存到每个源文件所在目录。

## 准备工作

从源码构建需要 **Go 1.25+** 和 **[bun](https://bun.sh)**（前端的包管理器，不是 npm），且仅限 Windows。如果只是运行已经构建好的 `faster-whisper-gui.exe`，这两样都不需要——只要下面三项。

1. **whisper.cpp（CUDA 版）**：从 [whisper.cpp releases](https://github.com/ggml-org/whisper.cpp/releases) 下载 `whisper-cublas-<cuda版本>-bin-x64.zip`（需要机器已装好匹配版本的 NVIDIA CUDA 驱动），解压后把 `whisper-cli.exe` 和相关 DLL（`ggml*.dll`、`whisper.dll`、`ggml-cuda.dll` 及 CUDA 运行时 DLL）放进 `bin/whisper/`。
2. **ffmpeg**：下载 Windows 版 ffmpeg（含 `ffmpeg.exe` + `ffprobe.exe`），放进 `bin/ffmpeg/`。
3. **模型文件**：下载至少一个 `ggml-*.bin` 模型（如 `ggml-small.bin`），放进 `models/`。

准备完成后目录结构大致是：

```
bin/whisper/whisper-cli.exe
bin/whisper/*.dll
bin/ffmpeg/ffmpeg.exe
bin/ffmpeg/ffprobe.exe
models/ggml-small.bin
```

`bin/`、`models/`、`tmp/` 不会随仓库分发（见 `.gitignore`），首次启动服务器时会自动创建空目录。

如果 ffmpeg、whisper-cli 或模型已经装在别处，不想再复制一份到程序目录下，也可以不放进上述目录，而是打开网页后在 **Environment Settings**（环境设置）面板里分别指定这几项的实际路径（点 "Browse" 按钮在本机磁盘上浏览选择，或直接填写完整路径），还可以设置媒体选择器默认打开的目录。设置会保存下来（可执行文件旁的 `settings.json`），重启程序后依然生效；未设置的项则继续使用上面的默认目录约定。

## 构建

```bash
cd web
bun install
bun run build
cd ..
go build ./cmd/server
```

`bun run build` 会把前端构建产物输出到 `internal/webui/dist/`，Go 通过 `go:embed` 把它编译进最终的单个可执行文件——所以必须先构建前端，再 `go build`。

## 运行

```bash
./server.exe
```

默认监听 `http://127.0.0.1:8080`（只监听本机回环地址，不对外网开放），用浏览器打开即可使用。可选参数：

- `-addr <host:port>`：修改监听地址
- `-root <dir>`：修改 `bin/`、`models/`、`tmp/` 所在的根目录（默认是可执行文件所在目录）

## 使用方法

1. **Select Media（选择媒体文件）**——浏览到一个或多个视频/音频文件，勾选每个想转录的文件；列表上方的排序按钮（名称/类型/修改时间/创建时间/大小，再点一次反向，文件夹始终排在最前）会记住你的选择，刷新页面后依然生效；跨文件夹导航时已勾选的项不会丢失。文件列表上方的路径框也支持直接输入或粘贴路径（比如从资源管理器"复制为路径"得到的路径）——粘贴一个文件夹会直接跳转过去，粘贴一个文件则会跳转到它所在的文件夹。
2. **Transcription Settings（转录设置）**——选一次模型和语言即可，这份配置会应用到本批次所有勾选的文件（不支持逐个文件单独配置）；输出位置可选"与源文件同目录"（默认）或自定义目录。点击 **Start Transcription** 会为每个勾选的文件各建一个任务并排队。
3. **Progress（进度）**——每个任务（不管在跑还是已完成）都有自己的一个标签页，方便同时盯着好几个文件的转录情况；底层其实仍是排队串行执行（见下方"架构简述"），切到后台的标签页也会持续实时更新，不会因为你在看别的标签就停止。任务完成后，点 **Save** 可以把这个任务的 `.srt` 另外复制一份到别的目录，或者点 **Save All Completed** 一键把本批次所有已完成任务的 `.srt` 都复制到同一个目录——这只是多存一份副本，原本保存在源文件旁边（或你指定的输出目录）的那份 `.srt`，在任务完成的那一刻就已经照常写好了，不受这个操作影响。
4. **Job History（任务历史）**——本次运行期间跑过的所有任务，点击任意一条可以重新打开（或跳转到）对应的 Progress 标签页。

## LLM 字幕校对（可选）

Whisper 识别日语时会有错字（同音异义词、汉字误转换、助词错误等）。本工具可以把字幕文本交给本机的 [Ollama](https://ollama.com) 大模型，只修正这类识别错误——不需要 Python。

**能做什么、不能做什么**：它只修正转录文本里的错字，绝不会改时间轴、字幕条数和顺序；模型听不到音频，所以也无法找回 Whisper 漏掉的内容。改动幅度过大的修改会被拒绝，保留原文。目前只支持日语。

**设置方法**

1. 安装 Ollama，并拉取一个支持日语的模型，例如 `ollama pull qwen2.5:14b`。
2. 在 **Settings**（设置）面板的 *LLM Proofreading (Ollama)* 一栏里选择模型（下拉列表显示 Ollama 报告的已安装模型；连不上 Ollama 时可以手动输入模型名）。服务地址默认是 `http://localhost:11434`。可选的 *API key environment variable* 填的是保存 API Key 的**环境变量名**（用于 OpenAI 兼容接口），Key 本身不会被保存。
3. Ollama 的模型存放位置由 Ollama **服务端进程**的 `OLLAMA_MODELS` 环境变量决定，而不是本工具：请在启动 `ollama serve` 之前设置好它（设置后需要重启 Ollama），否则模型可能被下载到 C 盘。

校对结束后 Ollama 可能还会把模型在显存里保留几分钟，所以下一个转录开始时它可能仍占着显存；但校对和转录本身不会同时运行（它们共用同一个一次只跑一个任务的队列）。

**额外校对规则（可选）**：在同一个 Settings 分组里的 *Extra proofreading rules* 文本框中，可以写下你自己的要求，每行一条，例如 `Always write person names in hiragana`（人名一律写成平假名）。这些规则会附加到每次校对发给模型的指令里，下面的两种模式都适用。上限 2000 字节（一个日文字符占 3 字节），留空表示不加规则。修改规则后，之前残留的 `.fixed.srt.cache.json` 不会再被沿用。模型不一定会严格遵守每条规则，内置的保护措施仍会拒绝改动幅度过大的修改。

**模式 A——转录完成后自动校对**：把语言选为日语，勾选 *Proofread with LLM after transcription*。校对后的字幕直接保存为 `<名称>.srt`，**不会**另外保留 Whisper 的原始输出。启动任务时就会检查 Ollama 是否可连接、模型是否已安装，所以问题会立刻提示，而不是等转录了很久才发现。如果校对失败或连不上 Ollama，清理后的转录字幕仍然会保存，任务会完成并提示"已跳过校对"；如果在校对阶段取消任务，未校对的字幕也仍会保存（转录阶段取消则和以前一样，不保存任何内容）。

**模式 B——校对已有的 `.srt`**：在文件浏览器里把 **Media** 切换到 **Subtitles**，勾选一个或多个 `.srt` 文件，点击 **Proofread**。结果写到输入文件旁边，名为 `<名称>.fixed.srt`，绝不会覆盖输入文件（已存在的 `.fixed.srt` 会被替换，`.fixed.srt` 文件本身也不会被再次校对）。如果部分批次失败，文件仍会写出，失败的部分保持原文；再次提交同一个输入文件时只会重做失败的批次（进度保存在输出文件旁的 `<名称>.fixed.srt.cache.json` 里，全部成功后它会自动删除）。如果所有批次都失败，则不会写出任何文件。

因为模式 A 不保留原始副本，建议先对几个文件用模式 B，把结果和原字幕对比之后，再放心使用模式 A。**已知限制**：除了内置的几项保护措施外，模型修改的质量并没有被评估过，请自行检查。

## 开发模式

一条命令同时启动 Go 后端和 Vite 前端开发服务器（需要在仓库根目录执行）：

```bash
go run ./cmd/dev
```

日志里 `[go]` 前缀是 Go 后端，`[vite]` 前缀是 Vite；打开 Vite 打印出的地址（通常是 `http://localhost:5173`）即可，它会把 `/api` 请求代理到 Go 后端（见 `web/vite.config.ts`），带 HMR。直接打开 Go 后端自己的端口看到的是上一次 `bun run build` 的嵌入版本，不是实时的前端源码。`Ctrl+C` 会同时优雅关闭两边（Go 用 `http.Server.Shutdown`，Vite 子进程通过 Windows Job Object 连带清理，包括 bun/vite 自己再拉起的子进程）。

`cmd/dev` 支持和 `cmd/server` 一样的 `-addr`/`-root` 参数；如果用 `-addr` 改了 Go 后端端口，Vite 那边的代理目标会通过 `FASTER_WHISPER_GUI_BACKEND_ADDR` 环境变量自动跟着变，不需要手动改 `vite.config.ts`。

也可以还是分两个终端手动跑（`cmd/dev` 本质上就是把下面两条命令合并到一起）：

```bash
# 终端 1（在仓库根目录执行；`go run` 下必须带 -root，原因见下）
go run ./cmd/server -root .
# 终端 2
cd web && bun run dev
```

### 常见问题："Environment check failed — ffmpeg/whisper-cli: ... go-build ... cannot find the file specified"

`-root` 默认是可执行文件所在目录。而 `go run` 会把程序编译到临时目录（`%LOCALAPPDATA%\go-build\...`），程序就去那里找 `bin\ffmpeg\ffmpeg.exe` 和 `bin\whisper\whisper-cli.exe`，自然找不到。解决办法任选其一：

- 在仓库根目录用 `go run ./cmd/dev`（它默认把 `-root` 设为当前目录）。
- 显式指定根目录：`go run ./cmd/server -root <仓库根目录>`。
- 先 `go build ./cmd/server`，再在包含 `bin\` 和 `models\` 的目录下运行生成的 `.exe`。

另外请确认 `bin\ffmpeg\` 和 `bin\whisper\` 里确实放了对应的可执行文件——这两个目录被 gitignore，需要手动放置（见"准备工作"）。

## 测试

```bash
go test ./...                    # 后端
cd web && bun run test           # 前端（vitest）
powershell -File scripts/build.ps1   # 一键：前端测试+构建、go vet/test、打包单个 exe
```

CI（`.github/workflows/ci.yml`）在 Windows 上跑同样的步骤，并带 `go test -race`。

## 架构简述

- **转录引擎**：whisper.cpp（子进程调用 `whisper-cli.exe`），不是 Python 版 faster-whisper——单机 Go 工具场景下不需要用户装 Python/CUDA 生态。
- **媒体选择**：服务器端文件浏览器（`GET /api/browse`），因为浏览器原生的文件选择/拖拽拿不到本地绝对路径，而"默认保存到源文件同目录"需要这个绝对路径。
- **批量任务，串行执行**：可以一次勾选多个视频/音频文件并共用一套模型/语言/输出配置一起启动，但它们仍会排队、一次只跑一个——单块 GPU 同时跑多个 whisper-cli 进程没有意义。Progress 面板的多标签页只是让你能并排观察多个任务的状态，并不是真的并行执行。
- **进度上报**：SSE——所有打开的任务共用一条流（`GET /api/events`，所以开很多个 Progress 标签也不会耗尽浏览器的连接数上限；`GET /api/jobs/{id}/events` 仍可单独订阅一个任务），主要信号来自 whisper-cli 输出的分段时间戳，辅以其自带的百分比行。
- **Save 是纯新增功能**：任务一完成，`.srt` 依然会照常写到它真正的目标位置，这一点完全没变；"Save"/"Save All Completed"（`POST /api/jobs/{id}/export`）只是按需把一个已完成任务的 `.srt` 再复制一份到另一个位置。
- **进程健壮性**：ffmpeg/whisper-cli 子进程通过 Windows Job Object 托管，取消任务（排队中或运行中）或本程序自身崩溃退出都不会留下孤儿进程。
- **仅限本机**：服务只监听回环地址，拒绝 `Host`/`Origin` 不是回环地址的请求（防 DNS 重绑定、跨站 POST），每个 `/api` 请求都必须带本次运行专属的密钥令牌（由服务返回的页面注入），只允许同源的 CSP，并拒绝 UNC/设备路径——这个 API 能浏览磁盘、能指定可执行文件，绝不能让你随手打开的网页够得着。
- 更完整的设计背景见根目录的 `CLAUDE.md`；为什么选 Go + whisper.cpp 而不是 Python + faster-whisper，见 [`docs/go-vs-python-whisper.md`](docs/go-vs-python-whisper.md)。

## 已知限制

- 任务历史仅存内存，重启后清空；最多保留最近 200 个任务，同时最多排队 64 个。
- 模型/二进制文件需手动下载放置，没有自动下载。
- 仅覆盖 CPU + NVIDIA CUDA；AMD/Intel 显卡的 Vulkan 版本不在范围内。
- LLM 校对仅支持日语，且需要另行安装 Ollama（或 OpenAI 兼容）服务；除内置保护措施外，其修改质量尚未经过评估。
- 仅支持 Windows。
