import { api, type BrowseKind, type Entry } from '../api'
import {
  delegateActivate,
  dirnameOf,
  errMsg,
  rowButton,
  requireEl,
  stripSurroundingQuotes,
} from '../dom'
import { activeTabId, openTabs, selectedMedia, selectedSubtitles, type TabInfo } from '../state'
import { summarizeFailures } from './jobFailures'
import { partitionSubtitles } from './proofread'
import {
  compareEntries,
  defaultDirFor,
  isSortKey,
  loadStoredSort,
  SORT_KEYS,
  SORT_LABELS,
  storeSort,
  type SortDir,
  type SortKey,
} from './entrySort'
import { createEntryLabel, keepFocusInList, renderListEmpty, renderListError, Sequencer } from './listing'
import { loadBrowserState, storeBrowserState } from '../uiMemory'

// The browser lists either media (to transcribe) or .srt subtitles (to
// proofread); each mode has its own selection store so switching never mixes them.
type BrowserMode = 'media' | 'srt'

const MODE_LABELS: Record<BrowserMode, string> = { media: 'Media', srt: 'Subtitles' }
const BROWSE_KIND: Record<BrowserMode, BrowseKind> = { media: 'media', srt: 'srt' }

function isSelectable(mode: BrowserMode, entry: Entry): boolean {
  return mode === 'media' ? entry.type === 'video' || entry.type === 'audio' : entry.type === 'subtitle'
}

function selectionStore(mode: BrowserMode): typeof selectedMedia {
  return mode === 'media' ? selectedMedia : selectedSubtitles
}

function toggleSelection(store: typeof selectedMedia, entry: Entry): void {
  const current = store.get()
  const idx = current.findIndex((e) => e.path === entry.path)
  if (idx === -1) {
    store.set([...current, entry])
  } else {
    store.set([...current.slice(0, idx), ...current.slice(idx + 1)])
  }
}

export function mountDirectoryBrowser(root: HTMLElement, onJobCreated: () => void = () => {}): void {
  root.innerHTML = `
    <div class="panel">
      <h2 class="browser-title">Select Media</h2>
      <div class="mode-switch" role="group" aria-label="What to browse">
        ${(['media', 'srt'] as const)
          .map(
            (m) =>
              `<button type="button" class="mode-option" data-mode="${m}" aria-pressed="false">${MODE_LABELS[m]}</button>`,
          )
          .join('')}
      </div>
      <div class="browser-toolbar">
        <input type="text" class="drive-select" aria-label="Drive or folder path"
               placeholder="Drive letter or paste a full path" autocomplete="off" spellcheck="false" />
      </div>
      <div class="selection-bar">
        <label class="select-all"><input type="checkbox" class="select-all-checkbox" disabled /><span class="select-all-text"> Select all in this folder</span></label>
        <span class="selection-count"></span>
        <button type="button" class="btn-link clear-selection" hidden>Clear</button>
        <button type="button" class="btn-primary proofread-btn" hidden disabled>Proofread</button>
      </div>
      <div class="proofread-note" role="status"></div>
      <div class="listing-header">
        <div class="breadcrumb"></div>
        <div class="header-actions">
          <div class="sort-controls">
            ${SORT_KEYS.map(
              (key) =>
                `<button type="button" class="sort-option" data-key="${key}" aria-pressed="false">${SORT_LABELS[key]}<span class="sort-arrow" aria-hidden="true"></span></button>`,
            ).join('')}
          </div>
          <button type="button" class="btn-link refresh-btn" aria-label="Refresh" title="Refresh" disabled>⟳</button>
        </div>
      </div>
      <ul class="entry-list"></ul>
    </div>
  `

  const title = requireEl<HTMLHeadingElement>(root, '.browser-title')
  const modeSwitch = requireEl<HTMLDivElement>(root, '.mode-switch')
  const proofreadBtn = requireEl<HTMLButtonElement>(root, '.proofread-btn')
  const proofreadNote = requireEl<HTMLDivElement>(root, '.proofread-note')
  const driveInput = requireEl<HTMLInputElement>(root, '.drive-select')
  const sortControls = requireEl<HTMLDivElement>(root, '.sort-controls')
  const refreshBtn = requireEl<HTMLButtonElement>(root, '.refresh-btn')
  const selectionCount = requireEl<HTMLSpanElement>(root, '.selection-count')
  const clearSelectionBtn = requireEl<HTMLButtonElement>(root, '.clear-selection')
  const selectAll = requireEl<HTMLInputElement>(root, '.select-all-checkbox')
  const selectAllLabel = requireEl<HTMLSpanElement>(root, '.select-all-text')
  const breadcrumb = requireEl<HTMLDivElement>(root, '.breadcrumb')
  const entryList = requireEl<HTMLUListElement>(root, '.entry-list')

  // What the page left behind: mode, folder and checked files come back after a
  // reload. The selections go into their stores before anything subscribes.
  const saved = loadBrowserState(localStorage)
  if (saved) {
    selectedMedia.set(saved.media)
    selectedSubtitles.set(saved.subtitles)
  }

  let mode: BrowserMode = saved?.mode ?? 'media'
  let currentEntries: Entry[] = []
  let currentPath = ''
  let restoredPathTried = false

  function saveState(): void {
    storeBrowserState(localStorage, {
      mode,
      // Until the first listing arrives keep the remembered folder.
      path: currentPath || saved?.path || '',
      media: selectedMedia.get(),
      subtitles: selectedSubtitles.get(),
    })
  }
  // The rows currently shown, by path: the delegated handlers look entries up
  // here instead of every row closing over its own.
  let entriesByPath = new Map<string, Entry>()
  const storedSort = loadStoredSort(localStorage)
  let sortKey: SortKey = storedSort?.key ?? 'name'
  let sortDir: SortDir = storedSort?.dir ?? 'asc'

  function updateSortControlsUI(): void {
    sortControls.querySelectorAll<HTMLButtonElement>('.sort-option').forEach((btn) => {
      const key = btn.dataset.key
      if (!isSortKey(key)) return
      const isActive = key === sortKey
      const arrow = requireEl<HTMLSpanElement>(btn, '.sort-arrow')
      btn.classList.toggle('active', isActive)
      btn.setAttribute('aria-pressed', String(isActive))
      if (isActive) {
        const ascending = sortDir === 'asc'
        btn.setAttribute('aria-label', `Sort by ${SORT_LABELS[key]}, ${ascending ? 'ascending' : 'descending'}`)
        arrow.textContent = ascending ? '↑' : '↓'
      } else {
        btn.setAttribute('aria-label', `Sort by ${SORT_LABELS[key]}`)
        arrow.textContent = ''
      }
    })
  }

  clearSelectionBtn.addEventListener('click', () => selectionStore(mode).set([]))

  // Selectable files of the folder being shown, in the order they are displayed.
  function visibleMedia(): Entry[] {
    return [...currentEntries].filter((e) => isSelectable(mode, e)).sort(compareEntries(sortKey, sortDir))
  }

  function updateSelectAllUI(): void {
    const media = visibleMedia()
    const selectedPaths = new Set(selectionStore(mode).get().map((e) => e.path))
    const count = media.filter((e) => selectedPaths.has(e.path)).length
    selectAll.disabled = media.length === 0
    selectAll.checked = media.length > 0 && count === media.length
    selectAll.indeterminate = count > 0 && count < media.length
  }

  // Checking selects every media file here (keeping what is already checked,
  // including files from other folders); unchecking deselects only this folder's.
  selectAll.addEventListener('change', () => {
    const media = visibleMedia()
    const store = selectionStore(mode)
    const current = store.get()
    if (selectAll.checked) {
      const have = new Set(current.map((e) => e.path))
      store.set([...current, ...media.filter((e) => !have.has(e.path))])
    } else {
      const here = new Set(media.map((e) => e.path))
      store.set(current.filter((e) => !here.has(e.path)))
    }
  })

  async function loadDrives(): Promise<void> {
    const drives = await api.drives()
    const firstDrive = drives[0]
    if (!firstDrive) {
      renderListError(entryList, 'No drives found')
      return
    }

    // Where the user left off, if it can still be listed (and only on the first
    // load, not when switching mode with no folder shown yet).
    if (saved?.path && !restoredPathTried) {
      restoredPathTried = true
      if ((await navigate(saved.path)) === null && currentPath) return
    }

    const settings = await api.settings().catch(() => null)
    const defaultDir = settings?.defaultVideoDir
    if (defaultDir && (await navigate(defaultDir)) === null) return
    // No default directory, or it can't be listed (moved, drive unplugged):
    // start at the first drive rather than leaving the user on an error.
    await navigate(firstDrive.name)
  }

  // A slower, earlier response must never overwrite a newer navigation's listing.
  const navSeq = new Sequencer()

  async function navigate(path: string): Promise<Error | null> {
    const ticket = navSeq.next()
    try {
      const requestedMode = mode
      const listing = await api.browse(path, BROWSE_KIND[requestedMode])
      if (!navSeq.isCurrent(ticket) || requestedMode !== mode) return null
      currentPath = listing.path
      saveState()
      driveInput.value = listing.path
      refreshBtn.disabled = false
      renderBreadcrumb(listing.path, listing.parent)
      renderEntries(listing.entries)
      return null
    } catch (err) {
      if (!navSeq.isCurrent(ticket)) return null
      const error = err instanceof Error ? err : new Error(String(err))
      const hadFocus = entryList.contains(document.activeElement)
      renderListError(entryList, error.message)
      keepFocusInList(entryList, hadFocus)
      // The rows on screen are gone, so select-all must not act on the old ones.
      currentEntries = []
      updateSelectAllUI()
      driveInput.value = currentPath
      return error
    }
  }

  async function navigateToPastedPath(raw: string): Promise<void> {
    const cleaned = stripSurroundingQuotes(raw)
    if (!cleaned || cleaned === currentPath) return
    const err = await navigate(cleaned)
    if (err && /is not a directory/i.test(err.message || '')) {
      const parent = dirnameOf(cleaned)
      if (parent) await navigate(parent)
    }
  }

  function renderBreadcrumb(path: string, parent?: string): void {
    breadcrumb.innerHTML = ''
    if (parent) {
      const up = document.createElement('button')
      up.type = 'button'
      up.textContent = '.. Up'
      up.className = 'btn-link'
      up.addEventListener('click', () => navigate(parent))
      breadcrumb.appendChild(up)
    }
    const span = document.createElement('span')
    span.className = 'current-path'
    span.textContent = path
    breadcrumb.appendChild(span)
  }

  function renderEntries(entries: Entry[]): void {
    currentEntries = entries
    renderSortedEntries()
  }

  function renderSortedEntries(): void {
    const entries = [...currentEntries].sort(compareEntries(sortKey, sortDir))
    entriesByPath = new Map(entries.map((e) => [e.path, e]))
    const hadFocus = entryList.contains(document.activeElement)
    entryList.innerHTML = ''
    updateSelectAllUI()
    if (entries.length === 0) {
      renderListEmpty(entryList)
      keepFocusInList(entryList, hadFocus)
      return
    }

    const selectedPaths = new Set(selectionStore(mode).get().map((e) => e.path))
    const rows = document.createDocumentFragment()
    for (const entry of entries) {
      const li = document.createElement('li')
      li.className = `entry entry-${entry.type}`
      li.dataset.path = entry.path

      if (isSelectable(mode, entry)) {
        li.classList.add('entry-media')
        const checkbox = document.createElement('input')
        checkbox.type = 'checkbox'
        checkbox.className = 'media-checkbox'
        checkbox.setAttribute('aria-label', `Select ${entry.name}`)
        checkbox.checked = selectedPaths.has(entry.path)
        li.appendChild(checkbox)
        if (checkbox.checked) li.classList.add('selected')
        // The checkbox is the focusable control on media rows (native semantics).
        li.appendChild(createEntryLabel(entry))
      } else {
        // A folder row gets a real button.
        const btn = rowButton()
        btn.appendChild(createEntryLabel(entry))
        li.appendChild(btn)
      }
      rows.appendChild(li)
    }
    entryList.appendChild(rows)
    keepFocusInList(entryList, hadFocus)
  }

  // One set of listeners for the whole list, however many rows it has. A click
  // on a media row's checkbox is left to its own change event so it can't
  // toggle twice.
  delegateActivate(
    entryList,
    '.entry',
    (li) => {
      const entry = li.dataset.path ? entriesByPath.get(li.dataset.path) : undefined
      if (!entry) return
      if (entry.type === 'dir') void navigate(entry.path)
      else if (isSelectable(mode, entry)) toggleSelection(selectionStore(mode), entry)
    },
    '.media-checkbox',
  )
  entryList.addEventListener('change', (e) => {
    const target = e.target as HTMLElement
    if (!target.matches('.media-checkbox')) return
    const path = target.closest<HTMLElement>('.entry')?.dataset.path
    const entry = path ? entriesByPath.get(path) : undefined
    if (entry && isSelectable(mode, entry)) toggleSelection(selectionStore(mode), entry)
  })

  driveInput.addEventListener('paste', () => setTimeout(() => navigateToPastedPath(driveInput.value), 0))
  driveInput.addEventListener('keydown', (e) => {
    if (e.key === 'Enter') {
      e.preventDefault()
      navigateToPastedPath(driveInput.value)
    }
  })
  driveInput.addEventListener('change', () => navigateToPastedPath(driveInput.value))
  driveInput.addEventListener('focus', () => driveInput.select())

  sortControls.addEventListener('click', (e) => {
    const btn = (e.target as HTMLElement).closest<HTMLButtonElement>('.sort-option')
    const key = btn?.dataset.key
    if (!isSortKey(key)) return
    if (key === sortKey) {
      sortDir = sortDir === 'asc' ? 'desc' : 'asc'
    } else {
      sortKey = key
      sortDir = defaultDirFor(key)
    }
    storeSort(localStorage, sortKey, sortDir)
    updateSortControlsUI()
    renderSortedEntries()
  })

  refreshBtn.addEventListener('click', async () => {
    if (!currentPath) return
    const hadFocus = document.activeElement === refreshBtn
    refreshBtn.disabled = true
    refreshBtn.classList.add('is-refreshing')
    try {
      await navigate(currentPath)
    } finally {
      refreshBtn.disabled = false
      refreshBtn.classList.remove('is-refreshing')
      if (hadFocus) refreshBtn.focus()
    }
  })

  // True while Proofread submissions are in flight (keeps the button disabled).
  let proofreading = false

  // Both stores feed the same list; only the active mode's selection is shown.
  function renderSelection(): void {
    const media = selectionStore(mode).get()
    const selectedPaths = new Set(media.map((v) => v.path))
    entryList.querySelectorAll<HTMLLIElement>('.entry-media').forEach((el) => {
      const isSelected = !!el.dataset.path && selectedPaths.has(el.dataset.path)
      el.classList.toggle('selected', isSelected)
      const checkbox = el.querySelector<HTMLInputElement>('.media-checkbox')
      if (checkbox) checkbox.checked = isSelected
    })
    selectionCount.textContent = media.length > 0 ? `${media.length} selected` : ''
    clearSelectionBtn.hidden = media.length === 0
    proofreadBtn.disabled = media.length === 0 || proofreading
    updateSelectAllUI()
  }
  // Like the other panels' store subscriptions these live as long as the page.
  selectedMedia.subscribe(() => {
    saveState()
    if (mode === 'media') renderSelection()
  })
  selectedSubtitles.subscribe(() => {
    saveState()
    if (mode === 'srt') renderSelection()
  })

  // ---- Media / Subtitles mode ---------------------------------------------

  function updateModeUI(): void {
    modeSwitch.querySelectorAll<HTMLButtonElement>('.mode-option').forEach((btn) => {
      btn.setAttribute('aria-pressed', String(btn.dataset.mode === mode))
      btn.classList.toggle('active', btn.dataset.mode === mode)
    })
    title.textContent = mode === 'media' ? 'Select Media' : 'Select Subtitles'
    proofreadBtn.hidden = mode !== 'srt'
    selectAllLabel.textContent = mode === 'media' ? ' Select all in this folder' : ' Select all subtitles in this folder'
  }

  function setMode(next: BrowserMode): void {
    if (next === mode) return
    mode = next
    saveState()
    proofreadNote.textContent = ''
    updateModeUI()
    // The rows on screen belong to the old mode: drop them and list the same
    // folder again. navigate()'s Sequencer ticket supersedes any listing still
    // in flight for the old mode.
    currentEntries = []
    entriesByPath = new Map()
    entryList.replaceChildren()
    renderSelection()
    if (currentPath) void navigate(currentPath)
    else loadDrives().catch((err) => renderListError(entryList, `Could not load drives: ${errMsg(err)}`))
  }

  modeSwitch.addEventListener('click', (e) => {
    const m = (e.target as HTMLElement).closest<HTMLElement>('.mode-option')?.dataset.mode
    if (m === 'media' || m === 'srt') setMode(m)
  })

  // ---- Proofread button ----------------------------------------------------

  proofreadBtn.addEventListener('click', async () => {
    const { toProofread, skipped } = partitionSubtitles(selectedSubtitles.get())
    const skippedNote =
      skipped.length > 0
        ? `Skipped ${skipped.length} already-proofread file${skipped.length === 1 ? '' : 's'} (.fixed.srt): ${skipped.map((e) => e.name).join(', ')}.`
        : ''
    if (toProofread.length === 0) {
      proofreadNote.textContent = skippedNote || 'Select at least one .srt file first.'
      // A selection of only .fixed.srt files can never be submitted: drop it.
      if (skipped.length > 0) selectedSubtitles.set([])
      return
    }
    proofreading = true
    proofreadNote.textContent = ''
    proofreadBtn.disabled = true
    try {
      // One request at a time, in selection order, so the queue keeps that order.
      const newTabs: TabInfo[] = []
      const submittedPaths = new Set<string>()
      const failures: { name: string; message: string }[] = []
      for (const file of toProofread) {
        try {
          const res = await api.proofread(file.path)
          newTabs.push({ id: res.jobId, mediaName: `${file.name} (proofread)` })
          submittedPaths.add(file.path)
        } catch (err) {
          failures.push({ name: file.name, message: errMsg(err) })
        }
      }
      const first = newTabs[0]
      if (first) {
        openTabs.set([...openTabs.get(), ...newTabs])
        activeTabId.set(first.id)
        onJobCreated()
      }
      proofreadNote.textContent = [skippedNote, summarizeFailures(failures)].filter(Boolean).join(' ')
      // Submitted files and skipped .fixed.srt files leave the selection; failed
      // ones stay checked for a retry. (Re-read the store: it may have changed.)
      const skippedPaths = new Set(skipped.map((e) => e.path))
      selectedSubtitles.set(selectedSubtitles.get().filter((f) => !submittedPaths.has(f.path) && !skippedPaths.has(f.path)))
    } finally {
      proofreading = false
      renderSelection()
    }
  })

  updateSortControlsUI()
  updateModeUI()
  renderSelection()
  loadDrives().catch((err) => renderListError(entryList, `Could not load drives: ${errMsg(err)}`))
}
