import { describe, expect, it } from 'vitest'
import { PROOFREAD_RULES_MAX_BYTES, normalizeRules, rulesBytes, rulesCounterText, rulesProblem } from './proofreadRules'

describe('normalizeRules', () => {
  it('converts CRLF, trims, keeps internal blank lines', () => {
    expect(normalizeRules('  a\r\n\r\nb \r\n')).toBe('a\n\nb')
    expect(normalizeRules(' \n ')).toBe('')
  })
})

describe('rulesBytes', () => {
  it('counts UTF-8 bytes, not characters', () => {
    expect(rulesBytes('abc')).toBe(3)
    expect(rulesBytes('人名')).toBe(6)
    expect(rulesBytes('  a\r\nb  ')).toBe(3)
  })
})

describe('rulesProblem', () => {
  it('accepts empty, normal and at-cap text', () => {
    expect(rulesProblem('')).toBeNull()
    expect(rulesProblem('Always write person names in hiragana\n人名はひらがなで')).toBeNull()
    expect(rulesProblem('a'.repeat(PROOFREAD_RULES_MAX_BYTES))).toBeNull()
  })
  it('rejects over the byte cap, counting bytes', () => {
    expect(rulesProblem('a'.repeat(PROOFREAD_RULES_MAX_BYTES + 1))).toMatch(/too long/)
    expect(rulesProblem('あ'.repeat(Math.floor(PROOFREAD_RULES_MAX_BYTES / 3) + 1))).toMatch(/too long/)
  })
  it('rejects control characters other than line breaks', () => {
    for (const bad of ['a\tb', 'a\u0000b', 'a\rb', 'a\u001bb', 'a\u007fb', 'a\u0085b']) {
      expect(rulesProblem(bad)).toMatch(/control characters/)
    }
    expect(rulesProblem('a\nb\r\nc')).toBeNull()
  })
})

describe('rulesCounterText', () => {
  it('reports rule count and byte usage', () => {
    expect(rulesCounterText('')).toBe(`No extra rules · 0 / ${PROOFREAD_RULES_MAX_BYTES} bytes`)
    expect(rulesCounterText('a')).toBe(`1 rule · 1 / ${PROOFREAD_RULES_MAX_BYTES} bytes`)
    expect(rulesCounterText('a\n\n人名')).toBe(`2 rules · 9 / ${PROOFREAD_RULES_MAX_BYTES} bytes`)
  })
})
