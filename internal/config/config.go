// Package config holds the server's runtime configuration: where the
// bundled binaries/models live and which port to listen on.
package config

import (
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"faster-whisper-gui/internal/settings"
)

// Config holds resolved absolute paths to everything the server needs on
// disk. All paths are rooted at the directory containing the running
// executable (or the current working directory in `go run`/tests), not the
// user's current directory, so the tool behaves the same regardless of where
// it's launched from.
type Config struct {
	Addr string // e.g. "127.0.0.1:8080"

	// APIToken is the shared secret every /api request must carry (header
	// X-Api-Token, or ?token= for EventSource). It is injected into the served
	// index.html, which a cross-origin page cannot read, so only the app's own
	// UI can call the API. Taken from FASTER_WHISPER_GUI_TOKEN when set (cmd/dev
	// shares one token with the Vite dev server), else random per process.
	APIToken string

	Root       string // repo/executable root
	WhisperDir string // bin/whisper
	FfmpegDir  string // bin/ffmpeg
	ModelsDir  string // models
	TmpDir     string // tmp

	WhisperCliPath string // bin/whisper/whisper-cli.exe
	FfmpegPath     string // bin/ffmpeg/ffmpeg.exe
	FfprobePath    string // bin/ffmpeg/ffprobe.exe

	// Settings holds user overrides for the paths above, saved from the web
	// UI. Use the Effective* methods, not the fields above directly, when
	// resolving what path to actually use.
	Settings *settings.Store
}

// Load resolves a Config rooted at root (pass "" to use the directory
// containing the current executable). It creates the conventional
// directories (bin/whisper, bin/ffmpeg, models, tmp) if they don't exist yet
// — a fresh checkout won't have them, and downstream directory-scanning code
// should never have to special-case ErrNotExist.
func Load(root string) (*Config, error) {
	if root == "" {
		exe, err := os.Executable()
		if err != nil {
			return nil, err
		}
		root = filepath.Dir(exe)
		// `go run` compiles to a throwaway directory under %TEMP% (go-build...);
		// using that as the root would put bin/, models/ and settings.json
		// somewhere that changes every run. Fall back to the working directory.
		if isGoRunDir(root) {
			if wd, err := os.Getwd(); err == nil {
				root = wd
			}
		}
	}

	cfg := &Config{
		Addr:       "127.0.0.1:8080",
		Root:       root,
		WhisperDir: filepath.Join(root, "bin", "whisper"),
		FfmpegDir:  filepath.Join(root, "bin", "ffmpeg"),
		ModelsDir:  filepath.Join(root, "models"),
		TmpDir:     filepath.Join(root, "tmp"),
	}
	token, err := newAPIToken()
	if err != nil {
		return nil, err
	}
	cfg.APIToken = token
	cfg.WhisperCliPath = filepath.Join(cfg.WhisperDir, "whisper-cli.exe")
	cfg.FfmpegPath = filepath.Join(cfg.FfmpegDir, "ffmpeg.exe")
	cfg.FfprobePath = filepath.Join(cfg.FfmpegDir, "ffprobe.exe")

	for _, dir := range []string{cfg.WhisperDir, cfg.FfmpegDir, cfg.ModelsDir, cfg.TmpDir} {
		if err := os.MkdirAll(dir, 0o755); err != nil {
			return nil, err
		}
	}

	settingsStore, err := settings.Load(filepath.Join(root, "settings.json"))
	if err != nil {
		return nil, err
	}
	cfg.Settings = settingsStore

	return cfg, nil
}

// EffectiveFfmpegPath returns the user-configured ffmpeg.exe override if
// one is set, else the conventional bin/ffmpeg/ffmpeg.exe default.
func (c *Config) EffectiveFfmpegPath() string {
	if p := c.Settings.Get().FfmpegPath; p != "" {
		return p
	}
	return c.FfmpegPath
}

// EffectiveFfprobePath returns ffprobe.exe next to the overridden
// ffmpeg.exe (ffmpeg distributions always ship both binaries side by side),
// or the conventional bin/ffmpeg/ffprobe.exe default if ffmpeg isn't
// overridden.
func (c *Config) EffectiveFfprobePath() string {
	if p := c.Settings.Get().FfmpegPath; p != "" {
		return filepath.Join(filepath.Dir(p), "ffprobe.exe")
	}
	return c.FfprobePath
}

// EffectiveWhisperCliPath returns the user-configured whisper-cli.exe
// override if one is set, else the conventional
// bin/whisper/whisper-cli.exe default.
func (c *Config) EffectiveWhisperCliPath() string {
	if p := c.Settings.Get().WhisperCliPath; p != "" {
		return p
	}
	return c.WhisperCliPath
}

// EffectiveModelsDir returns the user-configured models directory override
// if one is set, else the conventional models/ default.
func (c *Config) EffectiveModelsDir() string {
	if d := c.Settings.Get().ModelsDir; d != "" {
		return d
	}
	return c.ModelsDir
}

// EffectiveDefaultVideoDir returns the user-configured directory the video
// picker should open to on load, or "" if none is set — there is no
// conventional default here (unlike the other Effective* methods), since
// the video picker falls back to listing drives when this is unset.
func (c *Config) EffectiveDefaultVideoDir() string {
	return c.Settings.Get().DefaultVideoDir
}

// DefaultOllamaURL is the Ollama server address used when none is configured.
const DefaultOllamaURL = "http://localhost:11434"

// EffectiveOllamaURL returns the configured Ollama base URL, else the default.
func (c *Config) EffectiveOllamaURL() string {
	if u := c.Settings.Get().OllamaURL; u != "" {
		return u
	}
	return DefaultOllamaURL
}

// EffectiveOllamaModel returns the configured Ollama model name, or "".
func (c *Config) EffectiveOllamaModel() string {
	return c.Settings.Get().OllamaModel
}

// EffectiveProofreadRules returns the user's extra proofreading rules (one per
// line), or "" when none are set.
func (c *Config) EffectiveProofreadRules() string {
	return c.Settings.Get().ProofreadRules
}

// EffectiveOllamaAPIKey returns the value of the environment variable named by
// the OllamaKeyEnv setting, or "" when unset. The key itself is never stored.
func (c *Config) EffectiveOllamaAPIKey() string {
	name := c.Settings.Get().OllamaKeyEnv
	if name == "" {
		return ""
	}
	return os.Getenv(name)
}

// scratchSubtitleRe matches the scratch subtitle internal/job has whisper-cli
// write into tmp/ (<job id>.srt, where a job id is 8 random bytes in lower-case
// hex — see job.newJobID) before moving it next to the media.
var scratchSubtitleRe = regexp.MustCompile(`^[0-9a-f]{16}\.srt$`)

// CleanTmpDir removes leftovers from a previous run that crashed before its own
// cleanup ran (internal/job's queue otherwise removes each job's scratch WAV and
// scratch subtitle itself on both success and failure). Only top-level *.wav
// files and job-id-named *.srt files are touched — a mistaken -root pointing at
// a directory whose "tmp" holds someone's other files (their own subtitles
// included) must not wipe them — and a file that can't be removed (still
// locked) doesn't stop the rest: the errors are joined.
func (c *Config) CleanTmpDir() error {
	entries, err := os.ReadDir(c.TmpDir)
	if err != nil {
		return err
	}
	var errs []error
	for _, e := range entries {
		if e.IsDir() {
			continue
		}
		if !strings.EqualFold(filepath.Ext(e.Name()), ".wav") && !scratchSubtitleRe.MatchString(e.Name()) {
			continue
		}
		if err := os.Remove(filepath.Join(c.TmpDir, e.Name())); err != nil {
			errs = append(errs, err)
		}
	}
	return errors.Join(errs...)
}

// isGoRunDir reports whether dir looks like the throwaway build directory
// `go run` executes from: a "go-build..." directory under the OS temp dir.
// Requiring both avoids misfiring on a real install path that merely
// contains "go-build".
func isGoRunDir(dir string) bool {
	rel, err := filepath.Rel(os.TempDir(), dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") {
		return false
	}
	for _, part := range strings.Split(rel, string(filepath.Separator)) {
		if strings.HasPrefix(strings.ToLower(part), "go-build") {
			return true
		}
	}
	return false
}

// TokenEnvVar names the environment variable that pins the API token.
const TokenEnvVar = "FASTER_WHISPER_GUI_TOKEN"

func newAPIToken() (string, error) {
	if t := os.Getenv(TokenEnvVar); t != "" {
		return t, nil
	}
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return "", err
	}
	return hex.EncodeToString(b), nil
}
