import { describe, expect, it } from 'vitest'
import { isJobStatus, isTerminalStatus, jobStatusLabels } from './jobStatus'

describe('jobStatus', () => {
  it('proofreading is a known non-terminal status', () => {
    expect(isJobStatus('proofreading')).toBe(true)
    expect(isTerminalStatus('proofreading')).toBe(false)
    expect(jobStatusLabels.proofreading).toBe('Proofreading')
  })

  it('still rejects unknown statuses', () => {
    expect(isJobStatus('proofread')).toBe(false)
  })
})
