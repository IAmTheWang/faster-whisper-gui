package proofread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"

	"faster-whisper-gui/internal/atomicfile"
)

// Params are the per-run settings that affect the model's output and
// therefore the validity of cached results.
type Params struct {
	Model string
	// Rules are the user's extra proofreading rules (one per line, may be
	// empty). They change the system prompt, so they are part of the cache key.
	Rules string
}

// cacheFile is the sidecar format: results of completed batches, valid only
// for the exact input, model and prompt version named by Key.
type cacheFile struct {
	Key  string                 `json:"key"`
	Done map[int]map[int]string `json:"done"`
}

// cacheKey identifies the exact input, model, prompt version and extra rules a
// cache entry is valid for. The rules are hashed in their normalized form (the
// appended prompt suffix) and only when there are any, so without rules the
// key is exactly what it was before rules existed and old caches stay valid.
func cacheKey(input []byte, model, rules string) string {
	h := sha256.New()
	h.Write(input)
	h.Write([]byte{0})
	h.Write([]byte(model))
	h.Write([]byte{0})
	h.Write([]byte(PromptVersion))
	if suffix := rulesSuffix(rules); suffix != "" {
		h.Write([]byte{0})
		h.Write([]byte(suffix))
	}
	return hex.EncodeToString(h.Sum(nil))
}

// loadCache returns the cached batches for key, or nil when the file is
// missing, unparseable or keyed differently. Entries containing a line break
// are dropped, and a batch that lost an entry is dropped whole (Run then
// redoes it), because Run does not re-validate cached text.
func loadCache(path, key string) map[int]map[int]string {
	data, err := os.ReadFile(path)
	if err != nil {
		return nil
	}
	var c cacheFile
	if json.Unmarshal(data, &c) != nil || c.Key != key {
		return nil
	}
	out := make(map[int]map[int]string, len(c.Done))
	for lo, batch := range c.Done {
		clean := make(map[int]string, len(batch))
		ok := true
		for id, text := range batch {
			if strings.ContainsAny(text, "\r\n") {
				ok = false
				break
			}
			clean[id] = text
		}
		if ok {
			out[lo] = clean
		}
	}
	return out
}

func saveCache(path string, c cacheFile) error {
	return atomicfile.Write(path, func(w io.Writer) error {
		return json.NewEncoder(w).Encode(c)
	})
}

// proofreadParsed runs the engine over f and returns the new file contents.
// Only cues whose text changed are rewritten (as one line).
func proofreadParsed(ctx context.Context, chat ChatFunc, f File, rules string, done map[int]map[int]string, onProgress func(done, total int)) (File, Result, error) {
	texts := make([]string, len(f.Cues))
	for i, c := range f.Cues {
		texts[i] = c.Text()
	}
	res, err := Run(ctx, chat, texts, rules, done, onProgress)
	if err != nil {
		return f, res, err
	}
	out := f
	out.Cues = make([]Cue, len(f.Cues))
	copy(out.Cues, f.Cues)
	for i, t := range res.Texts {
		if t != texts[i] {
			out.Cues[i].Lines = []string{t}
		}
	}
	return out, res, nil
}

var errAllFailed = errors.New("proofreading failed for every batch; is the model server reachable?")

// ProofreadFile proofreads inPath and writes the result to outPath
// atomically. Progress is kept in outPath+".cache.json" so a rerun on the
// same input, model, rules and prompt version redoes only failed batches; the
// sidecar is removed only when no batch failed. inPath is never modified.
// When every batch failed nothing is written.
func ProofreadFile(ctx context.Context, chat ChatFunc, p Params, inPath, outPath string, onProgress func(done, total int)) (Stats, error) {
	data, err := os.ReadFile(inPath)
	if err != nil {
		return Stats{}, err
	}
	f, err := ParseSRT(data)
	if err != nil {
		return Stats{}, err
	}
	if filepath.Clean(inPath) == filepath.Clean(outPath) {
		return Stats{}, errors.New("output path must differ from the input path")
	}
	if si, err := os.Stat(inPath); err == nil {
		if so, err := os.Stat(outPath); err == nil && os.SameFile(si, so) {
			return Stats{}, errors.New("output path must differ from the input path")
		}
	}
	cachePath := outPath + ".cache.json"
	key := cacheKey(data, p.Model, p.Rules)

	out, res, err := proofreadParsed(ctx, chat, f, p.Rules, loadCache(cachePath, key), onProgress)
	if err != nil {
		// Canceled: keep what finished so a rerun can resume. Deliberately
		// best-effort: resume is only an optimisation.
		if len(res.Done) > 0 {
			_ = saveCache(cachePath, cacheFile{Key: key, Done: res.Done})
		}
		return res.Stats, err
	}
	if res.Stats.Batches > 0 && res.Stats.FailedBatches == res.Stats.Batches {
		return res.Stats, errAllFailed
	}
	if err := atomicfile.WriteBytes(outPath, WriteSRT(out)); err != nil {
		return res.Stats, err
	}
	if res.Stats.FailedBatches == 0 {
		_ = os.Remove(cachePath)
	} else {
		// Best effort: the output is already written and resume is only an
		// optimisation; FailedBatches tells the caller the result is partial.
		_ = saveCache(cachePath, cacheFile{Key: key, Done: res.Done})
	}
	return res.Stats, nil
}

// ProofreadSRTBytes proofreads SRT data in memory without any cache. Only
// changed cues are rewritten (as one line); everything else, including the
// BOM, line endings and trailing newline, is preserved. rules are the user's
// extra proofreading rules (may be empty).
func ProofreadSRTBytes(ctx context.Context, chat ChatFunc, src []byte, rules string, onProgress func(done, total int)) ([]byte, Stats, error) {
	f, err := ParseSRT(src)
	if err != nil {
		return nil, Stats{}, err
	}
	out, res, err := proofreadParsed(ctx, chat, f, rules, nil, onProgress)
	if err != nil {
		return nil, res.Stats, err
	}
	if res.Stats.Batches > 0 && res.Stats.FailedBatches == res.Stats.Batches {
		return nil, res.Stats, errAllFailed
	}
	return WriteSRT(out), res.Stats, nil
}
