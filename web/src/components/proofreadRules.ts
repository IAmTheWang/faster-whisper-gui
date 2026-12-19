// DOM-free helpers for the "extra proofreading rules" setting. They mirror the
// server-side validation in internal/httpapi (settings_handlers.go) so the
// panel can report a problem before saving; the server stays authoritative.

// Keep in sync with maxProofreadRulesBytes in internal/httpapi.
export const PROOFREAD_RULES_MAX_BYTES = 2000

const encoder = new TextEncoder()

// normalizeRules matches what the server stores: CRLF -> LF, surrounding
// whitespace trimmed. Internal blank lines are kept (the engine skips them).
export function normalizeRules(text: string): string {
  return text.replace(/\r\n/g, '\n').trim()
}

// rulesBytes is the UTF-8 size of the normalized rules, the unit the server's
// cap is expressed in (not characters: Japanese text is 3 bytes per character).
export function rulesBytes(text: string): number {
  return encoder.encode(normalizeRules(text)).length
}

// rulesProblem returns a user-facing message when the server would reject the
// rules (too long, or a control character other than a line break), else null.
export function rulesProblem(text: string): string | null {
  const rules = normalizeRules(text)
  if (encoder.encode(rules).length > PROOFREAD_RULES_MAX_BYTES) {
    return `Extra rules are too long (at most ${PROOFREAD_RULES_MAX_BYTES} bytes).`
  }
  // eslint-disable-next-line no-control-regex
  if (/[\u0000-\u0009\u000b-\u001f\u007f-\u009f]/.test(rules)) {
    return 'Extra rules must not contain control characters (tabs included).'
  }
  return null
}

// rulesCounterText is the live hint under the textarea: how many rules (non-blank
// lines) and how much of the byte budget is used.
export function rulesCounterText(text: string): string {
  const count = normalizeRules(text)
    .split('\n')
    .filter((l) => l.trim() !== '').length
  const label = count === 0 ? 'No extra rules' : count === 1 ? '1 rule' : `${count} rules`
  return `${label} · ${rulesBytes(text)} / ${PROOFREAD_RULES_MAX_BYTES} bytes`
}
