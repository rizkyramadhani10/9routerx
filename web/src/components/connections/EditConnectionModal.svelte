<!-- 9RouterX — this file is part of a port maintained by https://github.com/yanstd888/ — https://t.me/aiclub_id -->
<script lang="ts">
  import { t } from '../../lib/i18n.svelte'
  // The single Edit Connection modal, shared by the Providers tab and the
  // Quota Tracker (issue #158). Both used to keep their own copy of the same
  // nine `edit*` variables and the same markup, so any rule added here had to
  // be written twice. This component owns the state, the probe and the save.
  //
  // Credentials and the blocked-key rule are shared with credential.ts
  // (issue #154).
  import { api, type ProviderConnection } from '../../api/client'
  import {
    credentialPlaceholder,
    credentialUpdate,
    probeReplacementKey,
    type CredentialCheck
  } from './credential'
  import {
    emailPrivacy,
    formatEmailLabel,
    submittedConnectionName
  } from '../../lib/privacy'

  export interface ConnectionUpdate {
    name?: string
    priority?: number
    apiKey?: string
    testStatus?: string
    providerSpecificData?: { customHeaders?: Record<string, string>; [key: string]: unknown }
  }

  type TestStatus = 'ok' | 'error' | null

  interface Props {
    connection: ProviderConnection
    /** Dismiss without saving. Also what every dismiss control calls. */
    onClose: () => void
    /** Persist the accumulated payload, then let the caller refresh its list. */
    onSave: (payload: ConnectionUpdate) => Promise<void> | void
    /**
     * How a failed save reaches the user. Required on purpose: this prop was
     * optional, and the Quota Tracker omitted it, so a failed save silently
     * swallowed the error and left the user clicking Save on a modal that
     * refused to close. Making it required turns that into a type error at the
     * call site instead.
     */
    onSaveError: (message: string) => void
    /** Label for the Test Connection action. */
    testLabel?: string
    /** True to show a spinner glyph beside Test while it runs. */
    testSpinner?: boolean
  }

  let {
    connection,
    onClose,
    onSave,
    onSaveError,
    testLabel = 'Test Connection',
    testSpinner = true
  }: Props = $props()

  // Upstream Modal parity: Escape dismisses, backdrop click dismisses.
  $effect(() => {
    if (typeof window === 'undefined') return
    const onKey = (e: KeyboardEvent) => {
      if (e.key === 'Escape') onClose()
    }
    window.addEventListener('keydown', onKey)
    return () => window.removeEventListener('keydown', onKey)
  })

  // Seeded masked when privacy masking is on, so screen sharing does not
  // reveal the account email in the form. `originalName` keeps the untouched
  // value from the row: a masked label is a rendering, not a rename, and must
  // never be written back as the connection's name. `seededName` is what the
  // field actually opened with — save compares against that rather than
  // re-deriving the mask from live store state, which would go stale the
  // moment masking is toggled elsewhere while this modal is open.
  let originalName = $state(connection.name || '')
  let seededName = $state(formatEmailLabel(connection.name || '', $emailPrivacy))
  let name = $state(seededName)
  let priority = $state<number>(connection.priority ?? 1)
  // The value the priority field was seeded with. Saving sends priority only
  // when the field actually changed: a NULL-priority row has no number of its
  // own, so seeding the input with 1 and always sending it turned a plain
  // rename into an assignment of rank 1, colliding with whichever row already
  // held it.
  let seededPriority = $state<number>(connection.priority ?? 1)
  let testStatus = $state<TestStatus>(null)
  let testError = $state<string | null>(null)
  let isTesting = $state(false)
  let isSaving = $state(false)
  // A typed replacement key plus the verdict of the last probe against it.
  // Both are per-open and never persisted.
  let apiKey = $state('')
  let keyCheck = $state<CredentialCheck>(null)
  let keyError = $state<string | null>(null)
  let isCheckingKey = $state(false)

  // Per-account outbound headers. A provider-level override (the "Custom
  // headers" dialog on the provider card) applies to every account of that
  // provider, which cannot express the case this exists for: a gateway like
  // Constellation wants one X-Gate-Api-Key paired with each upstream
  // credential, so two accounts of the same provider must carry different
  // gateway keys. These rows are stored at
  // providerSpecificData.customHeaders and are layered over the provider-level
  // set for this account's requests only.
  interface HeaderRow {
    key: string
    value: string
  }
  const MAX_ACCOUNT_HEADERS = 20
  let headerRows = $state<HeaderRow[]>(seedHeaderRows(connection.providerSpecificData))
  let seededHeaders = $state(JSON.stringify(headersPayload(headerRows)))

  function seedHeaderRows(psd: unknown): HeaderRow[] {
    const map =
      psd && typeof psd === 'object' && 'customHeaders' in psd
        ? (psd as { customHeaders?: unknown }).customHeaders
        : undefined
    if (!map || typeof map !== 'object') return []
    const rows = Object.entries(map as Record<string, unknown>)
      .filter(([, v]) => typeof v === 'string' && v.trim() !== '')
      .map(([key, value]) => ({ key, value: String(value) }))
    return rows
  }

  // A blank name is a row still being typed; a blank value is an unfinished
  // entry. The server drops both, so sending them would show a header in the
  // UI that never reaches a request.
  function headersPayload(rows: HeaderRow[]): Record<string, string> {
    const out: Record<string, string> = {}
    for (const row of rows) {
      const key = row.key.trim()
      const value = row.value.trim()
      if (!key || !value) continue
      out[key] = value
    }
    return out
  }

  let headersDirty = $derived(JSON.stringify(headersPayload(headerRows)) !== seededHeaders)
  let headersTooMany = $derived(Object.keys(headersPayload(headerRows)).length > MAX_ACCOUNT_HEADERS)

  // Mirrors the server's screening so the operator sees the problem in the
  // field instead of in a silent drop: RFC 7230 token names, and no byte that
  // would break framing in a value.
  const HEADER_NAME_RE = /^[!#$%&'*+\-.^_`|~0-9A-Za-z]+$/
  function headerRowError(row: HeaderRow): string {
    const key = row.key.trim()
    if (!key) return ''
    if (!HEADER_NAME_RE.test(key)) return 'Not a valid header name.'
    if (hasLineBreak(row.value)) return 'Value cannot contain line breaks.'
    return ''
  }

  // Built from char codes so no escape sequence is involved: a value must not
  // carry NUL, LF or CR, which would split the outbound request.
  function hasLineBreak(v: string): boolean {
    for (let i = 0; i < v.length; i++) {
      const c = v.charCodeAt(i)
      if (c === 0 || c === 10 || c === 13) return true
    }
    return false
  }
  let anyHeaderError = $derived(headerRows.some((r) => headerRowError(r) !== ''))

  function addHeaderRow() {
    headerRows = [...headerRows, { key: '', value: '' }]
  }

  function removeHeaderRow(index: number) {
    headerRows = headerRows.filter((_, i) => i !== index)
  }

  const isOAuth = $derived(connection.authType === 'oauth')

  /** On-demand probe of the typed key, for the Check button beside the field. */
  async function checkReplacementKey() {
    if (!apiKey.trim()) return
    isCheckingKey = true
    keyError = null
    try {
      const { check, error } = await probeReplacementKey(connection, apiKey)
      keyCheck = check
      keyError = error
    } finally {
      isCheckingKey = false
    }
  }

  // Typing again invalidates the previous verdict: the last check answered a
  // different key than the one on screen now.
  function resetKeyCheck() {
    keyCheck = null
    keyError = null
  }

  async function testConnection() {
    isTesting = true
    testStatus = null
    testError = null
    try {
      const res = await api.testConnection(connection.id)
      if (res?.valid) {
        testStatus = 'ok'
      } else {
        testStatus = 'error'
        testError = res?.error || 'Test failed'
      }
    } catch (err) {
      testStatus = 'error'
      testError = err instanceof Error ? err.message : 'Test failed'
    } finally {
      isTesting = false
    }
  }

  async function save() {
    isSaving = true
    try {
      const submitted = submittedConnectionName(name, originalName, seededName)
      const payload: ConnectionUpdate = {
        name: submitted
      }
      // Omit an untouched priority: a NULL-priority row has no number of its
      // own, so always sending the seeded 1 would rewrite a plain rename into
      // a rank-1 assignment, tying with whoever already holds it and
      // recreating the un-reorderable pair the reorder endpoint repairs.
      if (priority !== seededPriority) {
        payload.priority = priority
      }
      const rotation = credentialUpdate(apiKey)
      if (rotation) {
        // A key the provider rejects is never written: the stored one is the
        // only thing keeping this account in rotation.
        const { check, error } = await probeReplacementKey(connection, rotation.apiKey)
        keyCheck = check
        keyError = error
        // Returning leaves the modal open with the reason on screen; the
        // stored key is still the one keeping this account in rotation.
        if (error) return
        payload.apiKey = rotation.apiKey
        // Only a provider that actually answered may mark the row active
        // again; an unsupported probe proves nothing about the new key.
        if (check === 'valid') payload.testStatus = 'active'
      }
      // Per-account headers are sent only when the operator changed them: the
      // update handler merges providerSpecificData, so an untouched set must
      // not be rewritten on every rename.
      if (headersDirty) {
        payload.providerSpecificData = { customHeaders: headersPayload(headerRows) }
      }
      await onSave(payload)
    } catch (err) {
      onSaveError(`Failed to save connection: ${err instanceof Error ? err.message : String(err)}`)
    } finally {
      isSaving = false
    }
  }
</script>

<div class="fixed inset-0 z-50 flex items-center justify-center p-4">
  <div
    class="absolute inset-0 bg-black/50 backdrop-blur-[2px] fade-in"
    onclick={onClose}
    role="presentation"
  ></div>
  <div
    class="relative w-full bg-surface border border-border-subtle rounded-[14px] shadow-[var(--shadow-elev)] fade-in max-w-md p-6"
  >
    <div class="flex items-center justify-between pb-3 border-b border-border-subtle mb-4">
      <h2 class="text-lg font-semibold text-text-main">{t('Edit Connection')}</h2>
      <button
        type="button"
        onclick={onClose}
        class="p-1 rounded text-text-muted hover:text-text-main cursor-pointer"
      >
        <span class="material-symbols-outlined text-lg">close</span>
      </button>
    </div>

    <div class="space-y-4">
      <div>
        <label class="block text-xs font-medium text-text-muted mb-1" for="edit-conn-name">{t('Name')}</label>
        <input
          id="edit-conn-name"
          bind:value={name}
          class="w-full px-2.5 py-1.5 text-xs border border-border rounded-md bg-background text-text-main focus:outline-none focus:border-primary"
        />
      </div>

      {#if connection.email}
        <div>
          <span class="block text-xs font-medium text-text-muted mb-1">{t('Email')}</span>
          <p class="text-xs text-text-main font-medium">{formatEmailLabel(connection.email, $emailPrivacy)}</p>
        </div>
      {/if}

      {#if !isOAuth}
        <div>
          <label class="block text-xs font-medium text-text-muted mb-1" for="edit-conn-key">{t('API (leave blank to keep the key on file)')}</label>
          <div class="flex gap-2">
            <input
              id="edit-conn-key"
              type="password"
              autocomplete="off"
              spellcheck="false"
              placeholder={credentialPlaceholder(connection)}
              bind:value={apiKey}
              oninput={resetKeyCheck}
              class="min-w-0 flex-1 px-2.5 py-1.5 text-xs border border-border rounded-md bg-background text-text-main focus:outline-none focus:border-primary"
            />
            <button
              type="button"
              onclick={checkReplacementKey}
              disabled={!apiKey.trim() || isCheckingKey || isSaving}
              class="shrink-0 px-2.5 py-1.5 text-xs font-semibold rounded-[8px] bg-surface-2 hover:bg-surface-3 text-text-main border border-border disabled:opacity-50 cursor-pointer"
            >
              {isCheckingKey ? 'Checking' : 'Check'}
            </button>
          </div>
          {#if keyCheck === 'valid'}
            <p class="mt-1.5 text-xs text-emerald-600 dark:text-emerald-400">{t('The provider accepted this key.')}</p>
          {:else if keyCheck === 'unsupported'}
            <p class="mt-1.5 text-xs text-text-subtle">{t('This provider has no key check, so the new key is saved unverified.')}</p>
          {:else if keyError}
            <p class="mt-1.5 text-xs text-red-500">{keyError}</p>
          {/if}
        </div>
      {/if}

      <div>
        <label class="block text-xs font-medium text-text-muted mb-1" for="edit-conn-priority">{t('Priority')}</label>
        <input
          id="edit-conn-priority"
          type="number"
          min="1"
          bind:value={priority}
          class="w-full px-2.5 py-1.5 text-xs border border-border rounded-md bg-background text-text-main focus:outline-none focus:border-primary"
        />
      </div>

      <details class="rounded-md border border-border-subtle bg-surface-2/50 px-3 py-2">
        <summary class="cursor-pointer text-xs font-medium text-text-muted">
          Custom headers for this account
          {#if Object.keys(headersPayload(headerRows)).length > 0}
            <span class="ml-1 text-text-subtle">({Object.keys(headersPayload(headerRows)).length})</span>
          {/if}
        </summary>
        <p class="mt-2 text-[11px] text-text-subtle">
          Sent on every request this account serves, after the provider-level headers. Use it when a
          gateway needs a second credential beside the key — for example an
          <span class="font-mono">X-Gate-Api-Key</span> paired with this account's own upstream key.
        </p>
        <div class="mt-2 space-y-2">
          {#each headerRows as row, index (index)}
            <div class="flex flex-col gap-1">
              <div class="flex flex-wrap items-center gap-2">
                <input
                  type="text"
                  placeholder="Header name"
                  aria-label={`Account header name ${index + 1}`}
                  value={row.key}
                  oninput={(e) => {
                    const value = (e.target as HTMLInputElement).value
                    headerRows = headerRows.map((r, i) => (i === index ? { ...r, key: value } : r))
                  }}
                  class="min-w-0 flex-1 px-2.5 py-1.5 font-mono text-xs border border-border rounded-md bg-background text-text-main focus:outline-none focus:border-primary"
                />
                <input
                  type="text"
                  placeholder="Value"
                  aria-label={`Account header value ${index + 1}`}
                  value={row.value}
                  oninput={(e) => {
                    const value = (e.target as HTMLInputElement).value
                    headerRows = headerRows.map((r, i) => (i === index ? { ...r, value } : r))
                  }}
                  class="min-w-0 flex-[2] px-2.5 py-1.5 font-mono text-xs border border-border rounded-md bg-background text-text-main focus:outline-none focus:border-primary"
                />
                <button
                  type="button"
                  onclick={() => removeHeaderRow(index)}
                  aria-label={`Remove account header ${index + 1}`}
                  class="shrink-0 p-1.5 rounded text-text-muted hover:text-text-main cursor-pointer"
                >
                  <span class="material-symbols-outlined text-base">delete</span>
                </button>
              </div>
              {#if headerRowError(row)}
                <p class="text-[11px] text-red-500">{headerRowError(row)}</p>
              {/if}
            </div>
          {/each}
        </div>
        <div class="mt-2 flex items-center justify-between">
          <button
            type="button"
            onclick={addHeaderRow}
            disabled={headerRows.length >= MAX_ACCOUNT_HEADERS}
            class="inline-flex items-center gap-1 px-2 py-1 text-xs text-text-muted hover:text-text-main disabled:opacity-50 cursor-pointer"
          >
            <span class="material-symbols-outlined text-sm">add</span>
            Add header
          </button>
          <span class="text-[11px] text-text-subtle">
            {Object.keys(headersPayload(headerRows)).length} / {MAX_ACCOUNT_HEADERS}
          </span>
        </div>
        {#if headersTooMany}
          <p class="mt-1 text-[11px] text-red-500">At most {MAX_ACCOUNT_HEADERS} headers.</p>
        {/if}
      </details>

      {#if testStatus}
        <div class="text-xs {testStatus === 'ok' ? 'text-green-500' : 'text-red-500'}">
          {testStatus === 'ok' ? 'Connection valid!' : testError || 'Test failed'}
        </div>
      {/if}

      <div class="flex items-center justify-between pt-2">
        <button
          type="button"
          onclick={testConnection}
          disabled={isTesting}
          class="px-3 py-1.5 text-xs font-semibold rounded-[8px] bg-surface-2 hover:bg-surface-3 text-text-main border border-border flex items-center gap-1.5 cursor-pointer disabled:opacity-50"
        >
          {#if testSpinner}
            <span class="material-symbols-outlined text-sm {isTesting ? 'animate-spin' : ''}">
              {isTesting ? 'progress_activity' : 'science'}
            </span>
          {/if}
          {isTesting ? 'Testing...' : testLabel}
        </button>

        <div class="flex gap-2">
          <button
            type="button"
            onclick={onClose}
            class="px-3 py-1.5 text-xs font-semibold rounded-[8px] bg-surface-2 hover:bg-surface-3 text-text-main border border-border cursor-pointer"
          >{t('Cancel')}</button>
          <button
            type="button"
            onclick={save}
            disabled={isSaving}
            class="px-3 py-1.5 text-xs font-semibold rounded-[8px] bg-brand-500 hover:bg-brand-600 text-white shadow-sm disabled:opacity-50 cursor-pointer"
          >
            {isSaving ? 'Saving...' : 'Save'}
          </button>
        </div>
      </div>
    </div>
  </div>
</div>