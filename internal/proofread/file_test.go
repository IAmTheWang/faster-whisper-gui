package proofread

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
)

const sampleSRT = "1\n00:00:01,000 --> 00:00:02,000\nこれは字幕の行です一\n\n2\n00:00:02,000 --> 00:00:03,000\nこれは字幕の行です二\n"

func writeFile(t *testing.T, path, s string) {
	t.Helper()
	if err := os.WriteFile(path, []byte(s), 0o644); err != nil {
		t.Fatal(err)
	}
}

func readFile(t *testing.T, path string) string {
	t.Helper()
	b, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func mustAtoi(s string) int {
	n, err := strconv.Atoi(s)
	if err != nil {
		panic(err)
	}
	return n
}

// fixChat appends "！" to every batch id's text.
func fixChat(ctx context.Context, system, user string, temp float64) (string, error) {
	ids := idsIn(user)
	texts := map[int]string{}
	for _, ln := range strings.Split(user, "\n") {
		if i := strings.Index(ln, "\t"); i > 0 {
			texts[mustAtoi(ln[:i])] = ln[i+1:]
		}
	}
	return reply(ids, func(id int) string { return texts[id] + "！" }), nil
}

func failChat(ctx context.Context, system, user string, temp float64) (string, error) {
	return "", errors.New("boom")
}

func TestProofreadFileWritesFixedAndLeavesInput(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, sampleSRT)
	st, err := ProofreadFile(context.Background(), fixChat, Params{Model: "m"}, in, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.Changed != 2 || st.FailedBatches != 0 {
		t.Fatalf("stats %+v", st)
	}
	if got := readFile(t, in); got != sampleSRT {
		t.Fatal("input modified")
	}
	if got := readFile(t, out); !strings.Contains(got, "一！") || !strings.Contains(got, "00:00:01,000 --> 00:00:02,000") {
		t.Fatalf("bad output %q", got)
	}
	if _, err := os.Stat(out + ".cache.json"); !os.IsNotExist(err) {
		t.Fatal("sidecar should be deleted")
	}
}

func TestProofreadFileAllBatchesFailWritesNothing(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, sampleSRT)
	_, err := ProofreadFile(context.Background(), failChat, Params{Model: "m"}, in, out, nil)
	if err == nil {
		t.Fatal("expected error")
	}
	if strings.Contains(err.Error(), "字幕") {
		t.Fatalf("error leaks text: %v", err)
	}
	if _, err := os.Stat(out); !os.IsNotExist(err) {
		t.Fatal("output must not exist")
	}
}

func bigSRT(n int) string {
	var b strings.Builder
	for i, tx := range mkTexts(n) {
		if i > 0 {
			b.WriteString("\n")
		}
		b.WriteString(strconv.Itoa(i+1) + "\n00:00:01,000 --> 00:00:02,000\n" + tx + "\n")
	}
	return b.String()
}

func TestProofreadFilePartialKeepsCacheAndRerunRedoesOnlyFailed(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, bigSRT(BatchSize+5)) // two batches: [0,30) and [30,35)
	// First run: the second batch (ids >= 30) always fails.
	chat1 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		if ids := idsIn(user); len(ids) > 0 && ids[0] >= BatchSize {
			return "", errors.New("boom")
		}
		return fixChat(ctx, system, user, temp)
	}
	st, err := ProofreadFile(context.Background(), chat1, Params{Model: "m"}, in, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.FailedBatches != 1 || st.Batches != 2 {
		t.Fatalf("stats %+v", st)
	}
	if _, err := os.Stat(out + ".cache.json"); err != nil {
		t.Fatalf("sidecar should remain: %v", err)
	}
	var mu sync.Mutex
	var firsts []int
	chat2 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		mu.Lock()
		firsts = append(firsts, idsIn(user)[0])
		mu.Unlock()
		return fixChat(ctx, system, user, temp)
	}
	st, err = ProofreadFile(context.Background(), chat2, Params{Model: "m"}, in, out, nil)
	if err != nil {
		t.Fatal(err)
	}
	if st.FailedBatches != 0 || len(firsts) != 1 || firsts[0] != BatchSize {
		t.Fatalf("stats %+v calls %v", st, firsts)
	}
	if st.Changed != BatchSize+5 {
		t.Fatalf("changed %d", st.Changed)
	}
	if _, err := os.Stat(out + ".cache.json"); !os.IsNotExist(err) {
		t.Fatal("sidecar should be deleted after full success")
	}
}

func TestCacheIgnoredWhenModelChanges(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, bigSRT(BatchSize+5))
	chat1 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		if ids := idsIn(user); ids[0] >= BatchSize {
			return "", errors.New("boom")
		}
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat1, Params{Model: "m1"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	chat2 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		calls++
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat2, Params{Model: "m2"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("expected both batches redone, got %d calls", calls)
	}
}

func TestCacheDiscardsEntriesWithNewlines(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	data := []byte(sampleSRT)
	writeFile(t, in, sampleSRT)
	// Craft a valid-key cache whose batch 0 contains a newline in one entry.
	c := cacheFile{Key: cacheKey(data, "m", ""), Done: map[int]map[int]string{
		0: {0: "これは字幕の行です一\n悪い", 1: "これは字幕の行です二！"},
	}}
	if err := saveCache(out+".cache.json", c); err != nil {
		t.Fatal(err)
	}
	calls := 0
	chat := func(ctx context.Context, system, user string, temp float64) (string, error) {
		calls++
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat, Params{Model: "m"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("tainted batch must be redone, calls=%d", calls)
	}
	if got := readFile(t, out); strings.Contains(got, "悪い") {
		t.Fatal("cached newline text leaked into output")
	}
}

func TestCacheUnparseableIgnored(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, sampleSRT)
	writeFile(t, out+".cache.json", "{not json")
	if _, err := ProofreadFile(context.Background(), fixChat, Params{Model: "m"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
}

func TestProofreadSRTBytesKeepsUnchangedMultiLineCue(t *testing.T) {
	src := "\xef\xbb\xbf1\r\n00:00:01,000 --> 00:00:02,000\r\nこれは字幕の\r\n行です一\r\n\r\n2\r\n00:00:02,000 --> 00:00:03,000\r\nこれは字幕の行です二"
	chat := func(ctx context.Context, system, user string, temp float64) (string, error) {
		return reply(idsIn(user), func(id int) string {
			if id == 1 {
				return "これは字幕の行です二！"
			}
			return "これは字幕の 行です一" // same as joined original
		}), nil
	}
	out, st, err := ProofreadSRTBytes(context.Background(), chat, []byte(src), "", nil)
	if err != nil {
		t.Fatal(err)
	}
	want := strings.Replace(src, "行です二", "行です二！", 1)
	if string(out) != want {
		t.Fatalf("got %q want %q", out, want)
	}
	if st.Changed != 1 {
		t.Fatalf("stats %+v", st)
	}
}

func TestProofreadFileJapanesePath(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "テスト・字幕")
	if err := os.Mkdir(dir, 0o755); err != nil {
		t.Fatal(err)
	}
	in, out := filepath.Join(dir, "動画・1.srt"), filepath.Join(dir, "動画・1.fixed.srt")
	writeFile(t, in, sampleSRT)
	if _, err := ProofreadFile(context.Background(), fixChat, Params{Model: "m"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(readFile(t, out), "一！") {
		t.Fatal("bad output")
	}
}

func TestProofreadFileRejectsOutputEqualToInput(t *testing.T) {
	dir := t.TempDir()
	in := filepath.Join(dir, "a.srt")
	writeFile(t, in, sampleSRT)
	for _, out := range []string{in, filepath.Join(dir, ".", "a.srt")} {
		if _, err := ProofreadFile(context.Background(), fixChat, Params{Model: "m"}, in, out, nil); err == nil {
			t.Fatalf("expected error for out=%q", out)
		}
	}
	if readFile(t, in) != sampleSRT {
		t.Fatal("input modified")
	}
	if _, err := os.Stat(in + ".cache.json"); !os.IsNotExist(err) {
		t.Fatal("no sidecar expected")
	}
}

func TestProofreadFileSidecarSaveFailureIsNotFatal(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, bigSRT(BatchSize+5))
	if err := os.Mkdir(out+".cache.json", 0o755); err != nil {
		t.Fatal(err)
	}
	chat := func(ctx context.Context, system, user string, temp float64) (string, error) {
		if ids := idsIn(user); ids[0] >= BatchSize {
			return "", errors.New("boom")
		}
		return fixChat(ctx, system, user, temp)
	}
	st, err := ProofreadFile(context.Background(), chat, Params{Model: "m"}, in, out, nil)
	if err != nil {
		t.Fatalf("unexpected error: %v", err)
	}
	if st.FailedBatches == 0 {
		t.Fatalf("stats %+v", st)
	}
	if _, err := os.Stat(out); err != nil {
		t.Fatal("output should be written")
	}
}

func TestCacheKeyWithoutRulesIsUnchanged(t *testing.T) {
	// The key as computed before extra rules existed. Empty (or blank) rules
	// must reproduce it exactly so existing sidecars stay valid.
	data := []byte("x")
	h := sha256.New()
	h.Write(data)
	h.Write([]byte{0})
	h.Write([]byte("m"))
	h.Write([]byte{0})
	h.Write([]byte(PromptVersion))
	old := hex.EncodeToString(h.Sum(nil))
	for _, r := range []string{"", " \n\r\n\t"} {
		if got := cacheKey(data, "m", r); got != old {
			t.Errorf("cacheKey with rules %q = %s, want the previous key %s", r, got, old)
		}
	}
	if PromptVersion != "1" {
		t.Errorf("PromptVersion = %q; adding rules must not bump it", PromptVersion)
	}
}

func TestCacheKeyDependsOnRules(t *testing.T) {
	data := []byte("x")
	none := cacheKey(data, "m", "")
	a := cacheKey(data, "m", "人名はひらがなで")
	b := cacheKey(data, "m", "人名はカタカナで")
	if a == none || b == none || a == b {
		t.Errorf("keys must differ per rules: none=%s a=%s b=%s", none, a, b)
	}
	// Whitespace-only differences do not change the effective prompt, so the
	// key stays the same.
	if got := cacheKey(data, "m", "  人名はひらがなで \r\n\n"); got != a {
		t.Errorf("normalization-equivalent rules produced a different key")
	}
}

func TestCacheIgnoredWhenRulesChange(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, bigSRT(BatchSize+5))
	chat1 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		if ids := idsIn(user); ids[0] >= BatchSize {
			return "", errors.New("boom")
		}
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat1, Params{Model: "m", Rules: "人名はひらがなで"}, in, out, nil); err != nil {
		t.Fatal(err)
	}
	count := func(rules string) int {
		calls := 0
		chat := func(ctx context.Context, system, user string, temp float64) (string, error) {
			calls++
			if !strings.HasSuffix(system, rulesSuffix(rules)) {
				t.Errorf("system prompt does not end with the rules suffix for %q", rules)
			}
			return fixChat(ctx, system, user, temp)
		}
		if _, err := ProofreadFile(context.Background(), chat, Params{Model: "m", Rules: rules}, in, out, nil); err != nil {
			t.Fatal(err)
		}
		return calls
	}
	if got := count("人名はカタカナで"); got != 2 {
		t.Fatalf("changed rules: expected both batches redone, got %d calls", got)
	}
}

func TestCacheReusedWhenRulesSame(t *testing.T) {
	dir := t.TempDir()
	in, out := filepath.Join(dir, "a.srt"), filepath.Join(dir, "a.fixed.srt")
	writeFile(t, in, bigSRT(BatchSize+5))
	p := Params{Model: "m", Rules: "人名はひらがなで"}
	chat1 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		if ids := idsIn(user); ids[0] >= BatchSize {
			return "", errors.New("boom")
		}
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat1, p, in, out, nil); err != nil {
		t.Fatal(err)
	}
	calls := 0
	chat2 := func(ctx context.Context, system, user string, temp float64) (string, error) {
		calls++
		return fixChat(ctx, system, user, temp)
	}
	if _, err := ProofreadFile(context.Background(), chat2, p, in, out, nil); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("expected only the failed batch redone, got %d calls", calls)
	}
}
