import { describe, expect, it } from 'vitest'
import type { Entry } from './api'
import {
  BROWSER_STORAGE_KEY,
  JOB_FORM_STORAGE_KEY,
  loadBrowserState,
  loadJobForm,
  storeBrowserState,
  storeJobForm,
  type JobFormState,
} from './uiMemory'

function fakeStorage(initial: Record<string, string> = {}) {
  const data = new Map(Object.entries(initial))
  return {
    data,
    getItem: (k: string) => data.get(k) ?? null,
    setItem: (k: string, v: string) => void data.set(k, v),
  }
}

const form: JobFormState = {
  modelId: 'large-v3',
  language: 'ja',
  proofread: true,
  outputMode: 'custom',
  outputDir: 'E:\\subtitles',
  maxLen: '',
  maxContext: '0',
}

function entry(path: string, type: Entry['type'] = 'video'): Entry {
  return { name: path.split('\\').pop() ?? path, path, type, size: 1, modTime: 2, createdTime: 3 }
}

describe('job form memory', () => {
  it('round-trips the form', () => {
    const s = fakeStorage()
    storeJobForm(s, form)
    expect(loadJobForm(s)).toEqual(form)
  })

  it('returns null when nothing is stored', () => {
    expect(loadJobForm(fakeStorage())).toBeNull()
  })

  it('returns null for corrupt or mistyped data', () => {
    for (const raw of ['not json', '[]', 'null', JSON.stringify({ ...form, outputMode: 'elsewhere' }), JSON.stringify({ ...form, proofread: 'yes' }), JSON.stringify({ ...form, modelId: 3 })]) {
      expect(loadJobForm(fakeStorage({ [JOB_FORM_STORAGE_KEY]: raw }))).toBeNull()
    }
  })

  it('survives a storage that throws', () => {
    const broken = {
      getItem: () => {
        throw new Error('denied')
      },
      setItem: () => {
        throw new Error('quota')
      },
    }
    expect(loadJobForm(broken)).toBeNull()
    expect(() => storeJobForm(broken, form)).not.toThrow()
  })
})

describe('browser state memory', () => {
  it('round-trips mode, folder and selections', () => {
    const s = fakeStorage()
    const state = {
      mode: 'srt' as const,
      path: 'F:\\AFider',
      media: [entry('F:\\a.mp4'), entry('F:\\b.mp3', 'audio')],
      subtitles: [entry('F:\\a.srt', 'subtitle')],
    }
    storeBrowserState(s, state)
    expect(loadBrowserState(s)).toEqual(state)
  })

  it('returns null when nothing is stored or the text is corrupt', () => {
    expect(loadBrowserState(fakeStorage())).toBeNull()
    expect(loadBrowserState(fakeStorage({ [BROWSER_STORAGE_KEY]: '{oops' }))).toBeNull()
  })

  it('drops malformed, duplicate and wrong-type entries but keeps the good ones', () => {
    const good = entry('F:\\a.mp4')
    const raw = JSON.stringify({
      mode: 'media',
      path: 'F:\\x',
      media: [good, good, { name: 'no path' }, entry('F:\\dir', 'dir'), entry('F:\\s.srt', 'subtitle'), 42, null],
      subtitles: 'nope',
    })
    const loaded = loadBrowserState(fakeStorage({ [BROWSER_STORAGE_KEY]: raw }))
    expect(loaded?.media).toEqual([good])
    expect(loaded?.subtitles).toEqual([])
  })

  it('falls back to media mode and an empty path for bad values', () => {
    const raw = JSON.stringify({ mode: 'weird', path: 7, media: [], subtitles: [] })
    expect(loadBrowserState(fakeStorage({ [BROWSER_STORAGE_KEY]: raw }))).toEqual({
      mode: 'media',
      path: '',
      media: [],
      subtitles: [],
    })
  })
})
