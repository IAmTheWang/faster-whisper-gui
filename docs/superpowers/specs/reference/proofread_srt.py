"""LLM proofreading of a Japanese SRT (timings untouched, text only).

Works with any OpenAI-compatible endpoint (Ollama: http://localhost:11434/v1,
DeepSeek: https://api.deepseek.com/v1, ...). Prints only numeric summaries.

usage:
  python -I proofread_srt.py <in.srt> <out.srt> --model qwen2.5:14b
      [--base-url http://localhost:11434/v1] [--api-key-env LLM_API_KEY]
      [--batch 30] [--context 3] [--max-change 0.5] [--retries 3]

Resumable: per-batch results are cached in <out.srt>.cache.json.
Rejected edits (too different / bad JSON) keep the original text.
"""
import argparse, json, os, sys, time, urllib.request, difflib
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from clean_srt import parse_srt  # cues: [start, end, [lines]]

SYSTEM = (
    "あなたは日本語字幕の校正者です。音声認識(Whisper)の誤認識だけを最小限に直してください。\n"
    "ルール:\n"
    "- 同音異義語・誤変換・助詞の誤り・明らかな聞き間違いのみ修正する。\n"
    "- 意味を足したり、言い換え・要約・検閲・丁寧語化をしない。口語や喘ぎ声の表記はそのまま残す。\n"
    "- 自信がない箇所は変更しない。\n"
    "- 入力のid数と同じ数のidを、同じ順序で返す。行の結合・分割は禁止。\n"
    '出力はJSONのみ: {"items":[{"id":番号,"text":"修正後"}]}\n'
    "[文脈]と付いた行は参考用で、出力に含めない。"
)


def chat(base, key, model, user, timeout=300, temp=0.1):
    body = json.dumps({
        "model": model, "temperature": temp,
        "response_format": {"type": "json_object"},
        "messages": [{"role": "system", "content": SYSTEM},
                     {"role": "user", "content": user}],
    }).encode()
    req = urllib.request.Request(base.rstrip("/") + "/chat/completions", body,
                                 {"Content-Type": "application/json",
                                  "Authorization": "Bearer " + key})
    with urllib.request.urlopen(req, timeout=timeout) as r:
        return json.load(r)["choices"][0]["message"]["content"]


def build_user(texts, lo, hi, ctx):
    lines = []
    for i in range(max(0, lo - ctx), lo):
        lines.append("[文脈] " + texts[i])
    for i in range(lo, hi):
        lines.append("%d\t%s" % (i, texts[i]))
    for i in range(hi, min(len(texts), hi + ctx)):
        lines.append("[文脈] " + texts[i])
    return "\n".join(lines)


def main():
    ap = argparse.ArgumentParser()
    ap.add_argument("inp"); ap.add_argument("out")
    ap.add_argument("--model", required=True)
    ap.add_argument("--base-url", default="http://localhost:11434/v1")
    ap.add_argument("--api-key-env", default="LLM_API_KEY")
    ap.add_argument("--batch", type=int, default=30)
    ap.add_argument("--context", type=int, default=3)
    ap.add_argument("--max-change", type=float, default=0.5,
                    help="reject an edit if similarity ratio drops below 1-this")
    ap.add_argument("--retries", type=int, default=3)
    ap.add_argument("--rule", action="append", default=[],
                    help="extra rule appended to the system prompt (repeatable)")
    a = ap.parse_args()
    if a.rule:
        global SYSTEM
        SYSTEM = SYSTEM + "\n\n追加ルール:\n" + "\n".join("- " + r for r in a.rule)

    key = os.environ.get(a.api_key_env, "ollama")
    cues = parse_srt(a.inp)
    texts = [" ".join(c[2]) for c in cues]
    cache_path = a.out + ".cache.json"
    cache = json.load(open(cache_path, encoding="utf-8")) if os.path.exists(cache_path) else {}
    new = list(texts)
    stats = dict(changed=0, rejected=0, failed_batches=0)

    for lo in range(0, len(texts), a.batch):
        hi = min(lo + a.batch, len(texts))
        k = str(lo)
        if k not in cache:
            def attempt(s, e):
                # Retry with a rising temperature: at 0.1 the same malformed
                # reply tends to repeat, so identical retries are wasted.
                user = build_user(texts, s, e, a.context)
                for t in range(a.retries):
                    try:
                        items = json.loads(chat(a.base_url, key, a.model, user,
                                                temp=0.1 + 0.3 * t))["items"]
                        got = {int(x["id"]): str(x["text"]).strip() for x in items}
                        if set(got) == set(range(s, e)):
                            return got
                    except Exception as ex:
                        print("batch %d-%d try %d: %s" % (s, e, t + 1, type(ex).__name__),
                              file=sys.stderr)
                        time.sleep(2)
                return None

            res = attempt(lo, hi)
            if res is None and hi - lo > 10:
                # Whole batch failed: split into groups of 10 (all-or-nothing).
                res = {}
                for s in range(lo, hi, 10):
                    part = attempt(s, min(s + 10, hi))
                    if part is None:
                        res = None
                        break
                    res.update(part)
            if res is None:
                stats["failed_batches"] += 1
                continue
            cache[k] = {str(i): v for i, v in res.items()}
            json.dump(cache, open(cache_path, "w", encoding="utf-8"), ensure_ascii=False)
        for i_s, v in cache[k].items():
            i = int(i_s)
            if not v or v == texts[i]:
                continue
            if difflib.SequenceMatcher(None, texts[i], v).ratio() < 1 - a.max_change:
                stats["rejected"] += 1
                continue
            new[i] = v
            stats["changed"] += 1
        print("progress %d/%d" % (hi, len(texts)), file=sys.stderr, flush=True)

    with open(a.out, "w", encoding="utf-8") as f:
        for n, (c, t) in enumerate(zip(cues, new), 1):
            f.write("%d\n%s --> %s\n%s\n\n" % (n, c[0], c[1], t))
    print("cues=%d changed=%d rejected=%d failed_batches=%d" %
          (len(cues), stats["changed"], stats["rejected"], stats["failed_batches"]))


if __name__ == "__main__":
    main()
