import type { Entry, Job } from '../api'
import { basenameOf } from '../dom'

// DOM-free helpers for the LLM proofreading feature.

// Proofreading is offered for Japanese only (the prompt is Japanese).
export function canOfferProofread(language: string): boolean {
  return language === 'ja'
}

// isFixedSrt: a proofread result (<name>.fixed.srt). The server refuses it as
// input, so the UI skips it before submitting.
export function isFixedSrt(name: string): boolean {
  return /\.fixed\.srt$/i.test(name)
}

// proofreadLabel is the display name of a job in the tab strip and history:
// proofread-only jobs carry the .srt they were given, not a media file.
export function proofreadLabel(job: Pick<Job, 'request'>): string {
  const r = job.request
  if (r.kind === 'proofread') return `${basenameOf(r.inputPath ?? r.mediaPath)} (proofread)`
  const name = basenameOf(r.mediaPath)
  return r.proofread ? `${name} (+ proofread)` : name
}

// partitionSubtitles splits a selection into files to submit and *.fixed.srt
// files to skip, preserving order.
export function partitionSubtitles(entries: readonly Entry[]): { toProofread: Entry[]; skipped: Entry[] } {
  const toProofread: Entry[] = []
  const skipped: Entry[] = []
  for (const e of entries) (isFixedSrt(e.name) ? skipped : toProofread).push(e)
  return { toProofread, skipped }
}
