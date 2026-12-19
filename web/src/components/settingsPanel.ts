import { api, type UpdateSettingsRequest } from '../api'
import { dirnameOf, errMsg, requireEl } from '../dom'
import { Sequencer } from './listing'
import { mountDirPicker, type PickerKind } from './dirPicker'
import { normalizeRules, rulesCounterText, rulesProblem } from './proofreadRules'

// The four path fields that have a Browse button.
type SettingsField = 'ffmpegPath' | 'whisperCliPath' | 'modelsDir' | 'defaultVideoDir'

const SETTINGS_FIELDS: readonly SettingsField[] = ['ffmpegPath', 'whisperCliPath', 'modelsDir', 'defaultVideoDir']

function isSettingsField(value: unknown): value is SettingsField {
  return (SETTINGS_FIELDS as readonly unknown[]).includes(value)
}

function isPickerKind(value: unknown): value is PickerKind {
  return value === 'exe' || value === 'dir'
}

// mountSettingsPanel lets the user override where ffmpeg.exe, whisper-cli.exe,
// and the models directory live, instead of requiring them under
// bin/ffmpeg, bin/whisper, models next to the program (see internal/config's
// Effective* methods and internal/settings). onSaved is called after a
// successful save/reset so main.ts can re-probe health and refresh the
// model dropdown.
export function mountSettingsPanel(root: HTMLElement, onSaved: () => void): void {
  root.innerHTML = `
    <div class="panel">
      <h2>Environment Settings</h2>
      <div class="field">
        <label for="setting-ffmpegPath">ffmpeg.exe Path</label>
        <div class="settings-row">
          <input type="text" id="setting-ffmpegPath" class="settings-input" data-field="ffmpegPath" placeholder="Use default path" />
          <button type="button" class="btn-secondary browse-btn" data-field="ffmpegPath" data-kind="exe">Browse</button>
        </div>
      </div>
      <div class="field">
        <label for="setting-whisperCliPath">whisper-cli.exe Path</label>
        <div class="settings-row">
          <input type="text" id="setting-whisperCliPath" class="settings-input" data-field="whisperCliPath" placeholder="Use default path" />
          <button type="button" class="btn-secondary browse-btn" data-field="whisperCliPath" data-kind="exe">Browse</button>
        </div>
      </div>
      <div class="field">
        <label for="setting-modelsDir">Models Directory</label>
        <div class="settings-row">
          <input type="text" id="setting-modelsDir" class="settings-input" data-field="modelsDir" placeholder="Use default path" />
          <button type="button" class="btn-secondary browse-btn" data-field="modelsDir" data-kind="dir">Browse</button>
        </div>
      </div>
      <div class="field">
        <label for="setting-defaultVideoDir">Default Media Directory</label>
        <div class="settings-row">
          <input type="text" id="setting-defaultVideoDir" class="settings-input" data-field="defaultVideoDir" placeholder="Not set — lists all drives by default" />
          <button type="button" class="btn-secondary browse-btn" data-field="defaultVideoDir" data-kind="dir">Browse</button>
        </div>
      </div>
      <div class="picker-mount"></div>
      <h3 class="settings-subhead">LLM Proofreading (Ollama)</h3>
      <div class="field">
        <label for="setting-ollamaUrl">Ollama URL</label>
        <input type="text" id="setting-ollamaUrl" class="settings-input" placeholder="Use default URL" autocomplete="off" spellcheck="false" />
      </div>
      <div class="field">
        <label for="setting-ollamaModel-text">Model</label>
        <div class="settings-row">
          <select id="setting-ollamaModel-select" class="settings-input ollama-model-select" aria-label="Ollama model" hidden></select>
          <input type="text" id="setting-ollamaModel-text" class="settings-input ollama-model-text" placeholder="Model name, e.g. qwen3:14b" autocomplete="off" spellcheck="false" />
          <button type="button" class="btn-secondary ollama-refresh-btn">Refresh models</button>
        </div>
        <div class="settings-hint ollama-note" aria-live="polite"></div>
      </div>
      <div class="field">
        <label for="setting-ollamaKeyEnv">API key environment variable (optional)</label>
        <input type="text" id="setting-ollamaKeyEnv" class="settings-input" placeholder="Name of the variable, not the key itself" autocomplete="off" spellcheck="false" />
      </div>
      <div class="field">
        <label for="setting-proofreadRules">Extra proofreading rules (optional)</label>
        <textarea id="setting-proofreadRules" class="settings-input settings-textarea" rows="4" placeholder="One rule per line, e.g. Always write person names in hiragana" autocomplete="off" spellcheck="false"></textarea>
        <div class="settings-hint rules-counter" aria-live="polite"></div>
        <div class="settings-hint">Added to the instructions of every proofread (after transcription or on an existing .srt).</div>
      </div>
      <div class="settings-actions">
        <button type="button" class="btn-primary save-btn">Save Settings</button>
        <button type="button" class="btn-secondary reset-btn">Reset to Default</button>
      </div>
      <div class="form-error" role="alert"></div>
    </div>
  `

  const inputs: Record<SettingsField, HTMLInputElement> = {
    ffmpegPath: requireEl<HTMLInputElement>(root, 'input[data-field="ffmpegPath"]'),
    whisperCliPath: requireEl<HTMLInputElement>(root, 'input[data-field="whisperCliPath"]'),
    modelsDir: requireEl<HTMLInputElement>(root, 'input[data-field="modelsDir"]'),
    defaultVideoDir: requireEl<HTMLInputElement>(root, 'input[data-field="defaultVideoDir"]'),
  }

  const ollamaUrlInput = requireEl<HTMLInputElement>(root, '#setting-ollamaUrl')
  const ollamaKeyEnvInput = requireEl<HTMLInputElement>(root, '#setting-ollamaKeyEnv')
  const proofreadRulesInput = requireEl<HTMLTextAreaElement>(root, '#setting-proofreadRules')
  const rulesCounter = requireEl<HTMLDivElement>(root, '.rules-counter')
  // The text input always holds the model value that gets saved; the select is
  // a convenience shown instead of it while Ollama reports installed models.
  const ollamaModelText = requireEl<HTMLInputElement>(root, '.ollama-model-text')
  const ollamaModelSelect = requireEl<HTMLSelectElement>(root, '.ollama-model-select')
  const ollamaRefreshBtn = requireEl<HTMLButtonElement>(root, '.ollama-refresh-btn')
  const ollamaNote = requireEl<HTMLDivElement>(root, '.ollama-note')

  const saveBtn = requireEl<HTMLButtonElement>(root, '.save-btn')
  const resetBtn = requireEl<HTMLButtonElement>(root, '.reset-btn')
  const formError = requireEl<HTMLDivElement>(root, '.form-error')

  const picker = mountDirPicker(requireEl<HTMLDivElement>(root, '.picker-mount'))

  function updateRulesCounter(): void {
    rulesCounter.textContent = rulesCounterText(proofreadRulesInput.value)
  }
  proofreadRulesInput.addEventListener('input', updateRulesCounter)

  async function loadSettings(): Promise<void> {
    const s = await api.settings()
    inputs.ffmpegPath.value = s.ffmpegPath
    inputs.ffmpegPath.placeholder = s.ffmpegDefault ? `Default: ${s.ffmpegDefault}` : 'No default path detected'
    inputs.whisperCliPath.value = s.whisperCliPath
    inputs.whisperCliPath.placeholder = s.whisperCliDefault ? `Default: ${s.whisperCliDefault}` : 'No default path detected'
    inputs.modelsDir.value = s.modelsDir
    inputs.modelsDir.placeholder = `Default: ${s.modelsDirDefault}`
    inputs.defaultVideoDir.value = s.defaultVideoDir
    ollamaUrlInput.value = s.ollamaUrl
    ollamaUrlInput.placeholder = s.ollamaUrlDefault ? `Default: ${s.ollamaUrlDefault}` : 'Use default URL'
    ollamaModelText.value = s.ollamaModel
    ollamaKeyEnvInput.value = s.ollamaKeyEnv
    proofreadRulesInput.value = s.proofreadRules
    updateRulesCounter()
  }

  // Latest wins: a slow answer for an earlier refresh must not overwrite a newer one.
  const ollamaSeq = new Sequencer()

  function showModelText(note: string): void {
    ollamaModelSelect.hidden = true
    ollamaModelText.hidden = false
    ollamaNote.textContent = note
  }

  async function refreshOllamaModels(): Promise<void> {
    const ticket = ollamaSeq.next()
    ollamaRefreshBtn.disabled = true
    try {
      const res = await api.ollamaModels()
      if (!ollamaSeq.isCurrent(ticket)) return
      if (!res.reachable || res.models.length === 0) {
        showModelText(
          res.reachable
            ? 'Ollama is reachable but reports no installed models: type a model name.'
            : `Ollama is not reachable${res.error ? ` (${res.error})` : ''}: type the model name.`,
        )
        return
      }
      const current = ollamaModelText.value.trim()
      const options = [{ value: '', label: 'Not set' }, ...res.models.map((m) => ({ value: m, label: m }))]
      if (current && !res.models.includes(current)) options.push({ value: current, label: `${current} (not installed)` })
      ollamaModelSelect.replaceChildren(
        ...options.map((o) => {
          const opt = document.createElement('option')
          opt.value = o.value
          opt.textContent = o.label
          return opt
        }),
      )
      ollamaModelSelect.value = current
      ollamaModelSelect.hidden = false
      ollamaModelText.hidden = true
      ollamaNote.textContent = ''
    } catch (err) {
      if (!ollamaSeq.isCurrent(ticket)) return
      showModelText(`Could not list models: ${errMsg(err)}. Type the model name.`)
    } finally {
      if (ollamaSeq.isCurrent(ticket)) ollamaRefreshBtn.disabled = false
    }
  }

  ollamaModelSelect.addEventListener('change', () => {
    ollamaModelText.value = ollamaModelSelect.value
  })
  ollamaRefreshBtn.addEventListener('click', () => void refreshOllamaModels())

  function openPicker(field: SettingsField, kind: PickerKind): void {
    formError.textContent = ''
    const current = inputs[field].value.trim()
    void picker.open({
      kind,
      initialPath: kind === 'exe' ? (dirnameOf(current) ?? undefined) : current || undefined,
      onSelect: (path) => {
        inputs[field].value = path
      },
    })
  }

  root.querySelectorAll<HTMLButtonElement>('.browse-btn').forEach((btn) => {
    btn.addEventListener('click', () => {
      const { field, kind } = btn.dataset
      if (isSettingsField(field) && isPickerKind(kind)) openPicker(field, kind)
    })
  })

  async function submit(body: UpdateSettingsRequest, busyBtn: HTMLButtonElement, busyLabel: string): Promise<void> {
    formError.textContent = ''
    const originalLabel = busyBtn.textContent
    saveBtn.disabled = true
    resetBtn.disabled = true
    busyBtn.textContent = busyLabel
    try {
      await api.updateSettings(body)
      await loadSettings()
      void refreshOllamaModels()
      onSaved()
    } catch (err) {
      formError.textContent = errMsg(err)
    } finally {
      saveBtn.disabled = false
      resetBtn.disabled = false
      busyBtn.textContent = originalLabel
    }
  }

  saveBtn.addEventListener('click', () => {
    const problem = rulesProblem(proofreadRulesInput.value)
    if (problem) {
      formError.textContent = problem
      return
    }
    return submit(
      {
        ffmpegPath: inputs.ffmpegPath.value.trim(),
        whisperCliPath: inputs.whisperCliPath.value.trim(),
        modelsDir: inputs.modelsDir.value.trim(),
        defaultVideoDir: inputs.defaultVideoDir.value.trim(),
        ollamaUrl: ollamaUrlInput.value.trim(),
        ollamaModel: ollamaModelText.value.trim(),
        ollamaKeyEnv: ollamaKeyEnvInput.value.trim(),
        proofreadRules: normalizeRules(proofreadRulesInput.value),
      },
      saveBtn,
      'Saving...',
    )
  })

  resetBtn.addEventListener('click', () =>
    submit(
      { ffmpegPath: '', whisperCliPath: '', modelsDir: '', defaultVideoDir: '', ollamaUrl: '', ollamaModel: '', ollamaKeyEnv: '', proofreadRules: '' },
      resetBtn,
      'Resetting...',
    ),
  )

  loadSettings()
    .then(() => refreshOllamaModels())
    .catch((err) => {
      formError.textContent = `Could not load settings: ${errMsg(err)}`
    })
}
