import { describe, expect, it } from 'vitest'
import type { Entry, Job } from '../api'
import { canOfferProofread, isFixedSrt, partitionSubtitles, proofreadLabel } from './proofread'

const job = (request: Partial<Job['request']>): Pick<Job, 'request'> => ({
  request: { mediaPath: '', modelId: 'm', language: 'ja', outputMode: 'same_as_source', ...request },
})

const sub = (name: string): Entry => ({
  name,
  path: `E:\\s\\${name}`,
  type: 'subtitle',
  size: 1,
  modTime: 0,
  createdTime: 0,
})

describe('canOfferProofread', () => {
  it('canOfferProofread only for ja', () => {
    expect(canOfferProofread('ja')).toBe(true)
    expect(canOfferProofread('en')).toBe(false)
    expect(canOfferProofread('auto')).toBe(false)
    expect(canOfferProofread('')).toBe(false)
    expect(canOfferProofread('JA')).toBe(false)
  })
})

describe('isFixedSrt', () => {
  it('isFixedSrt detects .fixed.srt case-insensitively', () => {
    expect(isFixedSrt('a.fixed.srt')).toBe(true)
    expect(isFixedSrt('A.FIXED.SRT')).toBe(true)
    expect(isFixedSrt('a.Fixed.Srt')).toBe(true)
    expect(isFixedSrt('a.srt')).toBe(false)
    expect(isFixedSrt('a.fixed.srt.bak')).toBe(false)
    expect(isFixedSrt('fixed.srt')).toBe(false)
  })
})

describe('proofreadLabel', () => {
  it('names a proofread job after its input subtitle', () => {
    expect(proofreadLabel(job({ kind: 'proofread', inputPath: 'E:\\s\\ep1.srt' }))).toBe('ep1.srt (proofread)')
  })
  it('names a transcription job after its media, flagging the proofread stage', () => {
    expect(proofreadLabel(job({ mediaPath: 'E:\\v\\a.mp4' }))).toBe('a.mp4')
    expect(proofreadLabel(job({ mediaPath: 'E:\\v\\a.mp4', proofread: true }))).toBe('a.mp4 (+ proofread)')
  })
})

describe('partitionSubtitles', () => {
  it('skips .fixed.srt files and keeps the rest in order', () => {
    const { toProofread, skipped } = partitionSubtitles([sub('a.srt'), sub('b.fixed.srt'), sub('c.srt')])
    expect(toProofread.map((e) => e.name)).toEqual(['a.srt', 'c.srt'])
    expect(skipped.map((e) => e.name)).toEqual(['b.fixed.srt'])
  })
})
