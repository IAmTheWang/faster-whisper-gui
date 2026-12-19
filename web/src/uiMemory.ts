import type { Entry, OutputMode } from './api'

// What the page remembers across a reload, kept in localStorage of this
// browser (like the media picker's sort order) and never sent to the server.
// DOM-free so it can be tested; every loader validates what it reads, because
// the stored text may be stale, hand-edited or from an older version, and a
// bad entry must degrade to "nothing remembered" instead of breaking startup.

type StorageLike = Pick<Storage, 'getItem' | 'setItem'>

export const JOB_FORM_STORAGE_KEY = 'jobConfigPanel.form'
export const BROWSER_STORAGE_KEY = 'directoryBrowser.state'

// ---- Transcription settings form ------------------------------------------

export interface JobFormState {
  modelId: string
  language: string
  proofread: boolean
  outputMode: OutputMode
  outputDir: string
  // Kept as the raw text of the number fields so a half-typed value survives too.
  maxLen: string
  maxContext: string
}

const MAX_TEXT = 1000

function readJSON(storage: StorageLike, key: string): Record<string, unknown> | null {
  try {
    const raw = storage.getItem(key)
    if (!raw) return null
    const parsed: unknown = JSON.parse(raw)
    if (typeof parsed !== 'object' || parsed === null || Array.isArray(parsed)) return null
    return parsed as Record<string, unknown>
  } catch {
    return null
  }
}

function writeJSON(storage: StorageLike, key: string, value: unknown): void {
  try {
    storage.setItem(key, JSON.stringify(value))
  } catch {
    // ignore (e.g. private browsing or quota)
  }
}

function text(value: unknown): string | null {
  return typeof value === 'string' && value.length <= MAX_TEXT ? value : null
}

export function loadJobForm(storage: StorageLike): JobFormState | null {
  const o = readJSON(storage, JOB_FORM_STORAGE_KEY)
  if (!o) return null
  const modelId = text(o.modelId)
  const language = text(o.language)
  const outputDir = text(o.outputDir)
  const maxLen = text(o.maxLen)
  const maxContext = text(o.maxContext)
  if (modelId === null || language === null || outputDir === null || maxLen === null || maxContext === null) return null
  if (o.outputMode !== 'same_as_source' && o.outputMode !== 'custom') return null
  if (typeof o.proofread !== 'boolean') return null
  return { modelId, language, proofread: o.proofread, outputMode: o.outputMode, outputDir, maxLen, maxContext }
}

export function storeJobForm(storage: StorageLike, state: JobFormState): void {
  writeJSON(storage, JOB_FORM_STORAGE_KEY, state)
}

// ---- File browser: folder, mode and checked files --------------------------

export type BrowserMode = 'media' | 'srt'

export interface BrowserState {
  mode: BrowserMode
  path: string
  media: Entry[]
  subtitles: Entry[]
}

// A sanity cap, far above any real selection.
const MAX_SELECTED = 5000

const ENTRY_TYPES = ['dir', 'video', 'audio', 'subtitle', 'file'] as const

function isEntry(value: unknown): value is Entry {
  if (typeof value !== 'object' || value === null) return false
  const e = value as Record<string, unknown>
  return (
    typeof e.name === 'string' &&
    typeof e.path === 'string' &&
    e.path !== '' &&
    typeof e.type === 'string' &&
    (ENTRY_TYPES as readonly string[]).includes(e.type) &&
    typeof e.size === 'number' &&
    typeof e.modTime === 'number' &&
    typeof e.createdTime === 'number'
  )
}

// Valid entries only, one per path, in stored order. Anything that is not an
// array yields an empty list.
function readEntries(value: unknown, type: (t: Entry['type']) => boolean): Entry[] {
  if (!Array.isArray(value)) return []
  const seen = new Set<string>()
  const out: Entry[] = []
  for (const item of value.slice(0, MAX_SELECTED)) {
    if (!isEntry(item) || !type(item.type) || seen.has(item.path)) continue
    seen.add(item.path)
    out.push({
      name: item.name,
      path: item.path,
      type: item.type,
      size: item.size,
      modTime: item.modTime,
      createdTime: item.createdTime,
    })
  }
  return out
}

export function loadBrowserState(storage: StorageLike): BrowserState | null {
  const o = readJSON(storage, BROWSER_STORAGE_KEY)
  if (!o) return null
  const mode: BrowserMode = o.mode === 'srt' ? 'srt' : 'media'
  const path = text(o.path) ?? ''
  return {
    mode,
    path,
    media: readEntries(o.media, (t) => t === 'video' || t === 'audio'),
    subtitles: readEntries(o.subtitles, (t) => t === 'subtitle'),
  }
}

export function storeBrowserState(storage: StorageLike, state: BrowserState): void {
  writeJSON(storage, BROWSER_STORAGE_KEY, state)
}
