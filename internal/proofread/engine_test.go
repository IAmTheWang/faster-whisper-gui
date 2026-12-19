package proofread

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"sync"
	"testing"
)

func init() { retryPause = 0 }

func mkTexts(n int) []string {
	t := make([]string, n)
	for i := range t {
		t[i] = "これは字幕の行です番号" + strconv.Itoa(i)
	}
	return t
}

// idsIn extracts the batch ids (non-context lines) from a user prompt.
func idsIn(user string) []int {
	var ids []int
	for _, ln := range strings.Split(user, "\n") {
		if strings.HasPrefix(ln, "[文脈] ") {
			continue
		}
		if i := strings.Index(ln, "\t"); i > 0 {
			if n, err := strconv.Atoi(ln[:i]); err == nil {
				ids = append(ids, n)
			}
		}
	}
	return ids
}

// reply builds a JSON reply echoing every id with text(id).
func reply(ids []int, text func(int) string) string {
	type it struct {
		ID   int    `json:"id"`
		Text string `json:"text"`
	}
	var items []it
	for _, id := range ids {
		items = append(items, it{id, text(id)})
	}
	b, _ := json.Marshal(map[string]any{"items": items})
	return string(b)
}

func TestRunAppliesEdits(t *testing.T) {
	texts := mkTexts(5)
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		return reply(idsIn(user), func(id int) string {
			if id == 2 {
				return texts[2] + "！"
			}
			return texts[id]
		}), nil
	}
	var prog [][2]int
	res, err := Run(context.Background(), chat, texts, "", nil, func(d, n int) { prog = append(prog, [2]int{d, n}) })
	if err != nil {
		t.Fatal(err)
	}
	if res.Texts[2] != texts[2]+"！" || res.Texts[1] != texts[1] {
		t.Fatalf("texts: %v", res.Texts)
	}
	want := Stats{Cues: 5, Changed: 1, Batches: 1}
	if res.Stats != want {
		t.Fatalf("stats %+v", res.Stats)
	}
	if len(prog) != 1 || prog[0] != [2]int{1, 1} {
		t.Fatalf("progress %v", prog)
	}
	if len(res.Done[0]) != 5 {
		t.Fatalf("done %v", res.Done)
	}
}

func TestRunRejectsLargeRewrite(t *testing.T) {
	texts := mkTexts(3)
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		return reply(idsIn(user), func(id int) string {
			if id == 1 {
				return "まったく違う文章になりました"
			}
			return texts[id]
		}), nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.Rejected != 1 || res.Stats.Changed != 0 || res.Texts[1] != texts[1] {
		t.Fatalf("%+v %v", res.Stats, res.Texts)
	}
}

func TestRunIdMismatchRetriesThenSplits(t *testing.T) {
	texts := mkTexts(25)
	calls := 0
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		calls++
		ids := idsIn(user)
		if len(ids) == 25 {
			ids = ids[1:] // drop an id
		}
		return reply(ids, func(id int) string { return texts[id] }), nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.FailedBatches != 0 {
		t.Fatalf("%+v", res.Stats)
	}
	if calls != Retries+3 { // 3 full tries + groups of 10,10,5
		t.Fatalf("calls %d", calls)
	}
	if len(res.Done[0]) != 25 {
		t.Fatalf("done %v", res.Done)
	}
}

func TestRunGarbageKeysFailsBatchKeepsOriginal(t *testing.T) {
	texts := mkTexts(4)
	chat := func(_ context.Context, _, _ string, _ float64) (string, error) {
		return `{"items":[{"":"x","id}:18,":"y"},{"id":1},{"id":"a","text":5},null,7,{"id":2,"text":null}]}`, nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.FailedBatches != 1 || res.Stats.Changed != 0 {
		t.Fatalf("%+v", res.Stats)
	}
	for i := range texts {
		if res.Texts[i] != texts[i] {
			t.Fatal("original not kept")
		}
	}
	if len(res.Done) != 0 {
		t.Fatalf("failed batch cached: %v", res.Done)
	}
}

func TestRunNonJSONAndWrongShapes(t *testing.T) {
	texts := mkTexts(2)
	for _, r := range []string{"", "hello", "[]", `{"items":3}`, `{"items":null}`, `{"items":{}}`, "{"} {
		chat := func(_ context.Context, _, _ string, _ float64) (string, error) { return r, nil }
		res, err := Run(context.Background(), chat, texts, "", nil, nil)
		if err != nil || res.Stats.FailedBatches != 1 {
			t.Fatalf("%q: %v %+v", r, err, res.Stats)
		}
	}
}

func TestRunEmptyTextKeepsOriginal(t *testing.T) {
	texts := mkTexts(3)
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		return reply(idsIn(user), func(id int) string {
			if id == 0 {
				return "  "
			}
			return texts[id]
		}), nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Texts[0] != texts[0] || res.Stats.Changed != 0 || res.Stats.FailedBatches != 0 {
		t.Fatalf("%+v %v", res.Stats, res.Texts)
	}
}

func TestRunTemperatureRisesOnRetry(t *testing.T) {
	texts := mkTexts(3)
	var temps []float64
	chat := func(_ context.Context, _, _ string, temp float64) (string, error) {
		temps = append(temps, temp)
		return "nope", nil
	}
	if _, err := Run(context.Background(), chat, texts, "", nil, nil); err != nil {
		t.Fatal(err)
	}
	want := []float64{0.1, 0.4, 0.7}
	if len(temps) != 3 {
		t.Fatalf("%v", temps)
	}
	for i, w := range want {
		if d := temps[i] - w; d > 1e-9 || d < -1e-9 {
			t.Fatalf("%v", temps)
		}
	}
}

func TestRunUsesCachedBatch(t *testing.T) {
	texts := mkTexts(3)
	done := map[int]map[int]string{0: {0: texts[0], 1: texts[1] + "。", 2: texts[2]}}
	chat := func(context.Context, string, string, float64) (string, error) {
		t.Fatal("chat called")
		return "", nil
	}
	res, err := Run(context.Background(), chat, texts, "", done, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Texts[1] != texts[1]+"。" || res.Stats.Changed != 1 {
		t.Fatalf("%+v %v", res.Stats, res.Texts)
	}
}

func TestRunCancel(t *testing.T) {
	texts := mkTexts(70)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		calls++
		cancel()
		return reply(idsIn(user), func(id int) string { return texts[id] }), nil
	}
	_, err := Run(ctx, chat, texts, "", nil, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err %v", err)
	}
	if calls != 1 {
		t.Fatalf("calls %d", calls)
	}
}

func TestRunCancelStopsRetrying(t *testing.T) {
	texts := mkTexts(3)
	ctx, cancel := context.WithCancel(context.Background())
	calls := 0
	chat := func(context.Context, string, string, float64) (string, error) {
		calls++
		cancel()
		return "", context.Canceled
	}
	_, err := Run(ctx, chat, texts, "", nil, nil)
	if !errors.Is(err, context.Canceled) || calls != 1 {
		t.Fatalf("%v %d", err, calls)
	}
}

func TestRunChatErrorIsFailedAttemptWithoutText(t *testing.T) {
	texts := mkTexts(2)
	chat := func(context.Context, string, string, float64) (string, error) {
		return "", fmt.Errorf("boom")
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil || res.Stats.FailedBatches != 1 {
		t.Fatalf("%v %+v", err, res.Stats)
	}
}

func TestRunNewlineInReplyFailsBatch(t *testing.T) {
	texts := mkTexts(3)
	chat := func(_ context.Context, _, user string, _ float64) (string, error) {
		return reply(idsIn(user), func(id int) string { return texts[id] + "\n続き" }), nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	if res.Stats.FailedBatches != 1 || res.Texts[0] != texts[0] {
		t.Fatalf("%+v", res.Stats)
	}
}

func TestRunToleratesFencesAndStringIds(t *testing.T) {
	texts := mkTexts(2)
	chat := func(context.Context, string, string, float64) (string, error) {
		return "```json\n{\"items\":[{\"id\":\"0\",\"text\":\"" + texts[0] + "\"},{\"id\":1.0,\"text\":\"" + texts[1] + "\"}]}\n```", nil
	}
	res, err := Run(context.Background(), chat, texts, "", nil, nil)
	if err != nil || res.Stats.FailedBatches != 0 {
		t.Fatalf("%v %+v", err, res.Stats)
	}
}

func TestBuildUserFormat(t *testing.T) {
	texts := []string{"a", "b", "c", "d", "e", "f"}
	got := BuildUser(texts, 2, 4)
	want := "[文脈] a\n[文脈] b\n2\tc\n3\td\n[文脈] e\n[文脈] f"
	if got != want {
		t.Fatalf("got %q", got)
	}
}

func TestSystemPromptWithRulesFormat(t *testing.T) {
	// No rules (or only blank ones) leave the prompt byte-identical.
	for _, r := range []string{"", "\n", "  \r\n \t\n"} {
		if got := SystemPromptWithRules(r); got != SystemPrompt {
			t.Errorf("rules %q changed the prompt: %q", r, got)
		}
	}
	// Same format as the reference script's --rule: header, then "- rule" lines;
	// blank lines are skipped and lines trimmed (CRLF tolerated).
	got := SystemPromptWithRules("  人名はひらがなで書く \r\n\n句読点を足さない\n")
	want := SystemPrompt + "\n\n追加ルール:\n- 人名はひらがなで書く\n- 句読点を足さない"
	if got != want {
		t.Errorf("prompt = %q, want %q", got, want)
	}
}

// fakeOllama records the system prompt of every chat request and answers
// with an unchanged item for every id in the user prompt.
func fakeOllama(t *testing.T) (*Client, func() []string) {
	t.Helper()
	var mu sync.Mutex
	var systems []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var body struct {
			Messages []struct{ Role, Content string } `json:"messages"`
		}
		_ = json.NewDecoder(r.Body).Decode(&body)
		var user string
		for _, m := range body.Messages {
			switch m.Role {
			case "system":
				mu.Lock()
				systems = append(systems, m.Content)
				mu.Unlock()
			case "user":
				user = m.Content
			}
		}
		text := map[int]string{}
		for _, ln := range strings.Split(user, "\n") {
			if i := strings.Index(ln, "\t"); i > 0 && !strings.HasPrefix(ln, "[文脈] ") {
				text[mustAtoi(ln[:i])] = ln[i+1:]
			}
		}
		content := reply(idsIn(user), func(id int) string { return text[id] })
		_ = json.NewEncoder(w).Encode(map[string]any{
			"choices": []any{map[string]any{"message": map[string]string{"content": content}}},
		})
	}))
	t.Cleanup(srv.Close)
	return &Client{BaseURL: srv.URL, Model: "m"}, func() []string {
		mu.Lock()
		defer mu.Unlock()
		return append([]string(nil), systems...)
	}
}

func TestRunSendsRulesInSystemPrompt(t *testing.T) {
	texts := mkTexts(3)
	c, systems := fakeOllama(t)
	if _, err := Run(context.Background(), c.Chat, texts, "Always write person names in hiragana\n人名はひらがなで", nil, nil); err != nil {
		t.Fatal(err)
	}
	got := systems()
	if len(got) != 1 {
		t.Fatalf("system prompts seen = %d, want 1", len(got))
	}
	want := SystemPrompt + "\n\n追加ルール:\n- Always write person names in hiragana\n- 人名はひらがなで"
	if got[0] != want {
		t.Errorf("system prompt = %q, want %q", got[0], want)
	}
}

func TestRunWithoutRulesSendsOriginalPrompt(t *testing.T) {
	c, systems := fakeOllama(t)
	if _, err := Run(context.Background(), c.Chat, mkTexts(3), " \n\n", nil, nil); err != nil {
		t.Fatal(err)
	}
	got := systems()
	if len(got) != 1 || got[0] != SystemPrompt {
		t.Errorf("system prompts = %q, want exactly the unmodified SystemPrompt", got)
	}
}
