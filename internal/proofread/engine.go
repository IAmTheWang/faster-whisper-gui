package proofread

import (
	"context"
	"encoding/json"
	"math"
	"strconv"
	"strings"
	"time"
)

// Engine tuning, mirroring the reference script
// docs/superpowers/specs/reference/proofread_srt.py.
const (
	BatchSize   = 30
	ContextCues = 3
	MaxChange   = 0.5
	Retries     = 3
	SplitSize   = 10
	// PromptVersion must be bumped whenever SystemPrompt or the user-prompt
	// format changes, so cached results are not reused.
	PromptVersion = "1"
)

// SystemPrompt is copied verbatim from the reference script's SYSTEM.
const SystemPrompt = "あなたは日本語字幕の校正者です。音声認識(Whisper)の誤認識だけを最小限に直してください。\n" +
	"ルール:\n" +
	"- 同音異義語・誤変換・助詞の誤り・明らかな聞き間違いのみ修正する。\n" +
	"- 意味を足したり、言い換え・要約・検閲・丁寧語化をしない。口語や喘ぎ声の表記はそのまま残す。\n" +
	"- 自信がない箇所は変更しない。\n" +
	"- 入力のid数と同じ数のidを、同じ順序で返す。行の結合・分割は禁止。\n" +
	"出力はJSONのみ: {\"items\":[{\"id\":番号,\"text\":\"修正後\"}]}\n" +
	"[文脈]と付いた行は参考用で、出力に含めない。"

// rulesHeader introduces the user's extra rules in the system prompt, exactly
// as the reference script's --rule option does.
const rulesHeader = "\n\n追加ルール:\n"

// rulesSuffix renders the user's extra proofreading rules (one per line) as
// the text appended to SystemPrompt: rulesHeader plus one "- line" per
// non-empty trimmed line. It is "" when there are no rules, so the prompt is
// then byte-identical to SystemPrompt.
func rulesSuffix(rules string) string {
	var lines []string
	for _, l := range strings.Split(rules, "\n") {
		if l = strings.TrimSpace(l); l != "" {
			lines = append(lines, "- "+l)
		}
	}
	if len(lines) == 0 {
		return ""
	}
	return rulesHeader + strings.Join(lines, "\n")
}

// SystemPromptWithRules returns SystemPrompt followed by the user's extra
// rules (see rulesSuffix). With no rules it is exactly SystemPrompt.
func SystemPromptWithRules(rules string) string {
	return SystemPrompt + rulesSuffix(rules)
}

// retryPause is the wait after a failed attempt; a variable so tests can
// zero it.
var retryPause = 2 * time.Second

// ChatFunc sends one system+user exchange to the model and returns the raw
// reply text.
type ChatFunc func(ctx context.Context, system, user string, temperature float64) (string, error)

// Stats summarises a run. It never contains subtitle text.
type Stats struct {
	Cues, Changed, Rejected, FailedBatches, Batches int
}

// Result is the outcome of Run. Texts[i] is the final single-line text of
// cue i. Done maps batch start index -> cue id -> model text for every
// batch that succeeded (cached ones included), for persisting by the caller.
type Result struct {
	Texts []string
	Stats Stats
	Done  map[int]map[int]string
}

// BuildUser renders the user prompt for cues [lo,hi): up to ContextCues
// context lines on each side prefixed "[文脈] ", then "id<TAB>text" lines.
func BuildUser(texts []string, lo, hi int) string {
	var lines []string
	for i := max(0, lo-ContextCues); i < lo; i++ {
		lines = append(lines, "[文脈] "+texts[i])
	}
	for i := lo; i < hi; i++ {
		lines = append(lines, strconv.Itoa(i)+"\t"+texts[i])
	}
	for i := hi; i < min(len(texts), hi+ContextCues); i++ {
		lines = append(lines, "[文脈] "+texts[i])
	}
	return strings.Join(lines, "\n")
}

// Run proofreads texts batch by batch. rules are the user's extra proofreading
// rules (one per line, may be empty) appended to the system prompt. done holds prior results (batch
// start -> id -> text) that are reused without calling chat. onProgress, if
// non-nil, is called after every batch. A canceled context returns
// ctx.Err(). Failed batches keep their original text and are counted in
// Stats.FailedBatches; nothing in the returned error or stats carries text.
func Run(ctx context.Context, chat ChatFunc, texts []string, rules string, done map[int]map[int]string, onProgress func(batchesDone, batches int)) (Result, error) {
	system := SystemPromptWithRules(rules)
	res := Result{
		Texts: append([]string(nil), texts...),
		Done:  map[int]map[int]string{},
	}
	n := len(texts)
	res.Stats.Cues = n
	res.Stats.Batches = (n + BatchSize - 1) / BatchSize

	batchNo := 0
	for lo := 0; lo < n; lo += BatchSize {
		if err := ctx.Err(); err != nil {
			return res, err
		}
		hi := min(lo+BatchSize, n)

		got, ok := done[lo]
		if !ok || !coversRange(got, lo, hi) {
			var err error
			got, err = proofBatch(ctx, chat, system, texts, lo, hi)
			if err != nil {
				return res, err
			}
		}
		if got == nil {
			res.Stats.FailedBatches++
		} else {
			res.Done[lo] = got
			for i := lo; i < hi; i++ {
				v := got[i]
				if v == "" || v == texts[i] {
					continue
				}
				if Similarity(texts[i], v) < 1-MaxChange {
					res.Stats.Rejected++
					continue
				}
				res.Texts[i] = v
				res.Stats.Changed++
			}
		}
		batchNo++
		if onProgress != nil {
			onProgress(batchNo, res.Stats.Batches)
		}
	}
	return res, nil
}

// coversRange reports whether m has exactly the ids lo..hi-1.
func coversRange(m map[int]string, lo, hi int) bool {
	if len(m) != hi-lo {
		return false
	}
	for i := lo; i < hi; i++ {
		if _, ok := m[i]; !ok {
			return false
		}
	}
	return true
}

// proofBatch tries the whole range, then (if larger than SplitSize) groups of
// SplitSize, all-or-nothing. A nil map with nil error means the batch failed.
func proofBatch(ctx context.Context, chat ChatFunc, system string, texts []string, lo, hi int) (map[int]string, error) {
	res, err := attempt(ctx, chat, system, texts, lo, hi)
	if err != nil || res != nil || hi-lo <= SplitSize {
		return res, err
	}
	all := map[int]string{}
	for s := lo; s < hi; s += SplitSize {
		part, err := attempt(ctx, chat, system, texts, s, min(s+SplitSize, hi))
		if err != nil || part == nil {
			return nil, err
		}
		for k, v := range part {
			all[k] = v
		}
	}
	return all, nil
}

// attempt asks the model about [lo,hi) up to Retries times with a rising
// temperature. It returns (nil, nil) when every try failed and a non-nil
// error only for context cancellation.
func attempt(ctx context.Context, chat ChatFunc, system string, texts []string, lo, hi int) (map[int]string, error) {
	user := BuildUser(texts, lo, hi)
	for t := 0; t < Retries; t++ {
		out, err := chat(ctx, system, user, 0.1+0.3*float64(t))
		if cerr := ctx.Err(); cerr != nil {
			return nil, cerr
		}
		if err == nil {
			if got, ok := parseReply(out, lo, hi); ok {
				return got, nil
			}
		}
		if t < Retries-1 && retryPause > 0 {
			timer := time.NewTimer(retryPause)
			select {
			case <-ctx.Done():
				timer.Stop()
				return nil, ctx.Err()
			case <-timer.C:
			}
		}
	}
	return nil, nil
}

// parseReply decodes {"items":[{"id":N,"text":"..."}]} tolerantly (code
// fences, surrounding prose, ids as numbers or numeric strings). ok is true
// only when the ids are exactly lo..hi-1 with no duplicates and no text
// contains a line break. Empty text is allowed (callers keep the original).
func parseReply(out string, lo, hi int) (map[int]string, bool) {
	a, b := strings.Index(out, "{"), strings.LastIndex(out, "}")
	if a < 0 || b < a {
		return nil, false
	}
	var doc struct {
		Items []json.RawMessage `json:"items"`
	}
	if json.Unmarshal([]byte(out[a:b+1]), &doc) != nil {
		return nil, false
	}
	got := make(map[int]string, len(doc.Items))
	for _, raw := range doc.Items {
		var it struct {
			ID   json.RawMessage `json:"id"`
			Text *string         `json:"text"`
		}
		if json.Unmarshal(raw, &it) != nil || it.Text == nil {
			return nil, false
		}
		id, ok := parseID(it.ID)
		if !ok {
			return nil, false
		}
		if _, dup := got[id]; dup {
			return nil, false
		}
		text := strings.TrimSpace(*it.Text)
		if strings.ContainsAny(text, "\r\n") {
			return nil, false
		}
		got[id] = text
	}
	if !coversRange(got, lo, hi) {
		return nil, false
	}
	return got, true
}

func parseID(raw json.RawMessage) (int, bool) {
	if len(raw) == 0 {
		return 0, false
	}
	var f float64
	if json.Unmarshal(raw, &f) != nil {
		var s string
		if json.Unmarshal(raw, &s) != nil {
			return 0, false
		}
		var err error
		if f, err = strconv.ParseFloat(strings.TrimSpace(s), 64); err != nil {
			return 0, false
		}
	}
	if f != math.Trunc(f) || math.Abs(f) > 1<<31 {
		return 0, false
	}
	return int(f), true
}
