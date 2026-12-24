import { createFileRoute, useNavigate, useSearch } from '@tanstack/react-router'
import { useMutation, useQuery, useQueryClient } from '@tanstack/react-query'
import { useEffect, useRef, useState } from 'react'
import type { ReactNode } from 'react'
import type { IconType } from 'react-icons'
import {
  MdAdd, MdClose, MdContentCopy, MdCheck, MdDelete, MdEdit,
  MdFormatListBulleted, MdInfoOutline, MdKey, MdKeyboardArrowDown, MdPause, MdPlayArrow,
  MdRefresh, MdStars, MdUpload, MdVisibility, MdWarning,
} from 'react-icons/md'
import {
  createAPIKey, getAPIKeyUsage, listAPIKeys, revokeAPIKey, rotateAPIKey, setAPIKeyDisabled, updateAPIKey,
} from '../../api/apiKeys'
import { getFolder, listRoot, resolvePathToFolder } from '../../api/folders'
import { meQueryOptions, preferencesQueryOptions } from '../../api/me'
import { FolderPrefixPicker } from '../../components/FolderPrefixPicker'
import { ApiKeyInfraBadges, useMyServers } from '../../components/ApiKeyInfraBadges'
import { ApiKeyUsageChart } from '../../components/ApiKeyUsageChart'
import {
  API_KEY_DEFAULT_GRACE_DAYS, API_KEY_DEFAULT_RATE_LIMIT_PER_MIN, API_KEY_LONG_LIVED_DAYS,
  API_KEY_MAX_RATE_LIMIT_PER_MIN, API_KEY_MAX_ROTATION_DAYS, API_KEY_ROTATION_CRITICAL_DAYS,
  API_KEY_ROTATION_WARN_DAYS,
} from '../../types/api'
import type {
  APIKey, APIKeyOperation, APIKeyScope, APIKeyUsageWindow, Folder, IssuedAPIKey, RotatedAPIKey,
} from '../../types/api'

const OPS: APIKeyOperation[] = ['read', 'list', 'write', 'delete']

// 'all' is a form-only convenience value — there's no wildcard operation
// server-side (see api/routes/services/api_key.go's validOperations). A
// scope row set to 'all' is expanded into the four real operations before
// the request is sent (see scopesToPayload) and collapsed back into a
// single row when an existing key with all four is opened for editing (see
// collapseScopesForEdit).
type LocalOperation = APIKeyOperation | 'all'

const OPERATION_META: Record<LocalOperation, { label: string; icon: IconType; badgeClass: string }> = {
  read: { label: 'Read', icon: MdVisibility, badgeClass: 'bg-blue-100 text-blue-700' },
  list: { label: 'List', icon: MdFormatListBulleted, badgeClass: 'bg-purple-100 text-purple-700' },
  write: { label: 'Write', icon: MdUpload, badgeClass: 'bg-green-100 text-green-700' },
  delete: { label: 'Delete', icon: MdDelete, badgeClass: 'bg-red-100 text-red-700' },
  all: { label: 'All actions', icon: MdStars, badgeClass: 'bg-amber-100 text-amber-700' },
}

const OPERATION_PICKER_OPTIONS: LocalOperation[] = [...OPS, 'all']

interface LocalScope {
  operation: LocalOperation
  path_prefix: string
  // Pinned drive (storage node + speed), carried through edits untouched so
  // a pin set through the API survives a save from this page.
  drive_id?: string | null
}

// scopesToPayload expands any 'all actions' rows into the four discrete
// operations the API understands and dedupes so the same operation+prefix
// pair (e.g. from two overlapping rows) isn't sent twice.
function scopesToPayload(scopes: LocalScope[]): APIKeyScope[] {
  const seen = new Set<string>()
  const out: APIKeyScope[] = []
  for (const s of scopes) {
    const ops = s.operation === 'all' ? OPS : [s.operation]
    for (const op of ops) {
      const key = `${op}:${s.path_prefix}`
      if (seen.has(key)) continue
      seen.add(key)
      out.push({ operation: op, path_prefix: s.path_prefix, drive_id: s.drive_id ?? null })
    }
  }
  return out
}

// collapseScopesForEdit is scopesToPayload's inverse: groups a persisted
// key's scopes by path_prefix (and pinned drive) and folds any group covering
// all four base operations back into a single 'all actions' row, so a key
// created via the star option round-trips cleanly when reopened for editing.
function collapseScopesForEdit(scopes: APIKeyScope[]): LocalScope[] {
  const byPrefix = new Map<string, APIKeyScope[]>()
  for (const s of scopes) {
    const k = `${s.path_prefix}\u0000${s.drive_id ?? ''}`
    const list = byPrefix.get(k) ?? []
    list.push(s)
    byPrefix.set(k, list)
  }
  const rows: LocalScope[] = []
  for (const group of byPrefix.values()) {
    const { path_prefix, drive_id } = group[0]
    const ops = new Set(group.map((s) => s.operation))
    if (group.length === OPS.length && OPS.every((op) => ops.has(op))) {
      rows.push({ operation: 'all', path_prefix, drive_id })
    } else {
      for (const s of group) rows.push({ operation: s.operation, path_prefix, drive_id })
    }
  }
  return rows
}

// The API's public domain — used in code samples so they can be copy-pasted
// verbatim instead of requiring a find-and-replace on a <your-domain>
// placeholder.
const APP_DOMAIN = 'https://apollo-sfs.com'

// Remembers that the user has dismissed the getting-started guide so it
// doesn't reopen automatically after they revoke their last key.
const GUIDE_DISMISSED_KEY = 'apollo_apikey_guide_dismissed'

const DAY_MS = 24 * 60 * 60 * 1000

// formatMDY renders a date as mm-dd-yyyy (local time).
function formatMDY(d: Date | string): string {
  const date = typeof d === 'string' ? new Date(d) : d
  const mm = String(date.getMonth() + 1).padStart(2, '0')
  const dd = String(date.getDate()).padStart(2, '0')
  return `${mm}-${dd}-${date.getFullYear()}`
}

function formatMDYTime(d: string): string {
  return `${formatMDY(d)} ${new Date(d).toLocaleTimeString([], { hour: '2-digit', minute: '2-digit' })}`
}

function daysSince(iso: string): number {
  return Math.floor((Date.now() - new Date(iso).getTime()) / DAY_MS)
}

const ROTATION_ADVICE = `For security, users are encouraged to refresh API keys every ${API_KEY_ROTATION_WARN_DAYS} days.`

// rotationAge classifies how long ago a key's secret was minted, for the
// refresh button's color and tooltip.
function rotationAge(k: APIKey): { days: number; level: 'ok' | 'warn' | 'critical' } {
  const days = daysSince(k.rotated_at)
  if (days > API_KEY_ROTATION_CRITICAL_DAYS) return { days, level: 'critical' }
  if (days > API_KEY_ROTATION_WARN_DAYS) return { days, level: 'warn' }
  return { days, level: 'ok' }
}

async function copyText(text: string, setCopied: (v: boolean) => void) {
  try {
    await navigator.clipboard.writeText(text)
    setCopied(true)
    setTimeout(() => setCopied(false), 1500)
  } catch { /* noop */ }
}

interface Search {
  // When present, the create form is pre-opened and prefilled with this prefix.
  // Used by the share-directory modal's "Create a key for this directory" CTA.
  prefix?: string
  // Key id to pause — the "Disable this API key" button in the rotation email
  // links here.
  disable?: string
}

export const Route = createFileRoute('/_auth/settings/api-keys')({
  validateSearch: (search: Record<string, unknown>): Search => ({
    prefix: typeof search.prefix === 'string' ? search.prefix : undefined,
    disable: typeof search.disable === 'string' ? search.disable : undefined,
  }),
  component: RouteComponent,
})

function RouteComponent() {
  const { data: user } = useQuery(meQueryOptions)
  const navigate = useNavigate()
  const search = useSearch({ from: '/_auth/settings/api-keys' })
  const queryClient = useQueryClient()
  const { data, isLoading } = useQuery({ queryKey: ['api-keys'], queryFn: () => listAPIKeys() })
  const [creating, setCreating] = useState(search.prefix !== undefined)
  const [editingId, setEditingId] = useState<string | null>(null)
  const [issued, setIssued] = useState<IssuedAPIKey | null>(null)
  const [copiedIssued, setCopiedIssued] = useState(false)
  const [guideOpen, setGuideOpen] = useState(false)
  const [notice, setNotice] = useState<{ tone: 'ok' | 'error'; text: string } | null>(null)
  const handledDisable = useRef(false)

  useEffect(() => {
    if (search.prefix !== undefined) setCreating(true)
  }, [search.prefix])

  // Auto-open the guide the first time a premium/admin user lands here with
  // no keys yet. Once dismissed it only comes back via the info button.
  useEffect(() => {
    if (
      !isLoading && data && (user?.is_premium || user?.is_admin) &&
      data.items.length === 0 && !localStorage.getItem(GUIDE_DISMISSED_KEY)
    ) {
      setGuideOpen(true)
    }
  }, [isLoading, data, user])

  const invalidate = () => queryClient.invalidateQueries({ queryKey: ['api-keys'] })

  const revoke = useMutation({
    mutationFn: (id: string) => revokeAPIKey(id),
    onSuccess: invalidate,
  })

  const toggleDisabled = useMutation({
    mutationFn: ({ id, disabled }: { id: string; disabled: boolean }) => setAPIKeyDisabled(id, disabled),
    onSuccess: (k) => {
      invalidate()
      setNotice({ tone: 'ok', text: k.disabled_at ? `“${k.name}” is disabled. Every request made with it is rejected until you resume it.` : `“${k.name}” is active again.` })
    },
    onError: (err) => setNotice({ tone: 'error', text: err instanceof Error ? err.message : 'Failed to update key' }),
  })

  // ?disable=<id> (from the rotation email): confirm, then pause the key.
  useEffect(() => {
    if (!search.disable || !data || handledDisable.current) return
    handledDisable.current = true
    const k = data.items.find((x) => x.id === search.disable)
    navigate({ to: '/settings/api-keys' as never, search: {} as never, replace: true })
    if (!k || k.revoked_at) {
      setNotice({ tone: 'error', text: 'That API key was not found on your account, or it has been revoked.' })
      return
    }
    if (k.disabled_at) {
      setNotice({ tone: 'ok', text: `“${k.name}” is already disabled.` })
      return
    }
    if (confirm(`Disable “${k.name}”? Every request made with it — including its previous secret — will be rejected until you resume it here.`)) {
      toggleDisabled.mutate({ id: k.id, disabled: true })
    }
  }, [search.disable, data, navigate, toggleDisabled])

  const dismissGuide = () => {
    setGuideOpen(false)
    localStorage.setItem(GUIDE_DISMISSED_KEY, '1')
  }

  if (!user) return <p className="text-sm text-gray-500">Loading…</p>

  if (!user.is_premium && !user.is_admin) {
    return (
      <div className="max-w-xl mx-auto">
        <h1 className="text-xl font-semibold text-gray-900">API Keys</h1>
        <div className="mt-6 p-6 rounded-xl border-2 border-amber-200 bg-amber-50">
          <p className="text-sm text-gray-700 m-0 mb-4">
            API keys for the SFS S3-like API are part of the Premium tier.
          </p>
          <button
            onClick={() => navigate({ to: '/premium' as never })}
            className="px-4 py-2 text-sm bg-blue-600 hover:bg-blue-700 text-white rounded-lg font-medium cursor-pointer transition-colors"
          >
            Upgrade to Premium
          </button>
        </div>
      </div>
    )
  }

  const keys = data?.items ?? []

  function closeCreate() {
    setCreating(false)
    navigate({ to: '/settings/api-keys' as never, search: {} as never, replace: true })
  }

  return (
    <div className="max-w-3xl mx-auto" data-tour="api-keys-list">
      <div className="flex items-center justify-between mb-6">
        <h1 className="text-xl font-semibold text-gray-900 m-0">API Keys</h1>
        {!creating && (
          <div className="flex items-center gap-2">
            <button
              onClick={() => setGuideOpen(true)}
              title="How API keys work"
              aria-label="How API keys work"
              className="inline-flex items-center justify-center w-9 h-9 text-gray-500 hover:text-gray-700 hover:bg-gray-100 rounded-lg border border-gray-200 cursor-pointer transition-colors"
            >
              <MdInfoOutline className="text-lg" />
            </button>
            <button
              onClick={() => { setEditingId(null); setCreating(true) }}
              className="inline-flex items-center gap-1.5 px-3 py-2 text-sm bg-blue-600 hover:bg-blue-700 text-white rounded-lg font-medium cursor-pointer transition-colors"
            >
              <MdAdd /> New key
            </button>
          </div>
        )}
      </div>

      {guideOpen && <ApiKeyGuideModal onClose={dismissGuide} />}

      {notice && (
        <div className={`mb-4 flex items-start justify-between gap-3 rounded-lg border px-3 py-2 text-xs ${
          notice.tone === 'ok' ? 'border-green-200 bg-green-50 text-green-800' : 'border-red-200 bg-red-50 text-red-700'
        }`}>
          <span>{notice.text}</span>
          <button onClick={() => setNotice(null)} aria-label="Dismiss" className="bg-transparent border-0 p-0 cursor-pointer text-current">
            <MdClose />
          </button>
        </div>
      )}

      {issued && (
        <NewKeyBanner
          issued={issued}
          copied={copiedIssued}
          onCopy={() => copyText(issued.raw_key, setCopiedIssued)}
          onDismiss={() => setIssued(null)}
        />
      )}

      {creating && (
        <div className="mb-6 border border-gray-200 rounded-xl p-4 bg-white">
          <KeyForm
            initial={null}
            initialPrefix={search.prefix ?? ''}
            onCreated={(k) => {
              setIssued(k)
              closeCreate()
              invalidate()
            }}
            onUpdated={closeCreate}
            onCancel={closeCreate}
          />
        </div>
      )}

      {isLoading ? (
        <p className="text-sm text-gray-500">Loading keys…</p>
      ) : keys.length === 0 ? (
        <p className="text-sm text-gray-400">You don&rsquo;t have any API keys yet.</p>
      ) : (
        <ul className="list-none p-0 m-0 flex flex-col gap-3">
          {keys.map((k) => (
            <KeyCard
              key={k.id}
              apiKey={k}
              editing={editingId === k.id}
              onEdit={() => { setCreating(false); setEditingId((cur) => (cur === k.id ? null : k.id)) }}
              onCloseEdit={() => setEditingId(null)}
              onUpdated={() => { setEditingId(null); invalidate() }}
              onRotated={invalidate}
              onToggleDisabled={() => {
                if (k.disabled_at) {
                  toggleDisabled.mutate({ id: k.id, disabled: false })
                } else if (confirm(`Pause “${k.name}”? Every request made with it is rejected until you resume it.`)) {
                  toggleDisabled.mutate({ id: k.id, disabled: true })
                }
              }}
              togglePending={toggleDisabled.isPending && toggleDisabled.variables?.id === k.id}
              onRevoke={() => { if (confirm(`Revoke ${k.name}? This cannot be undone.`)) revoke.mutate(k.id) }}
            />
          ))}
        </ul>
      )}
    </div>
  )
}

function KeyCard({
  apiKey: k, editing, onEdit, onCloseEdit, onUpdated, onRotated, onToggleDisabled, togglePending, onRevoke,
}: {
  apiKey: APIKey
  editing: boolean
  onEdit: () => void
  onCloseEdit: () => void
  onUpdated: () => void
  onRotated: () => void
  onToggleDisabled: () => void
  togglePending: boolean
  onRevoke: () => void
}) {
  const [infoOpen, setInfoOpen] = useState(false)
  const [rotated, setRotated] = useState<RotatedAPIKey | null>(null)
  const [rotateError, setRotateError] = useState<string | null>(null)
  const { data: prefs } = useQuery(preferencesQueryOptions)
  const graceDays = prefs?.api_key_grace_days ?? API_KEY_DEFAULT_GRACE_DAYS

  const rotate = useMutation({
    mutationFn: () => rotateAPIKey(k.id),
    onSuccess: (r) => { setRotated(r); setRotateError(null); onRotated() },
    onError: (err) => setRotateError(err instanceof Error ? err.message : 'Rotation failed'),
  })

  const disabled = k.disabled_at !== null
  const active = !k.revoked_at
  const overdue = active && k.next_rotation_at !== null && new Date(k.next_rotation_at).getTime() < Date.now()
  const age = rotationAge(k)

  function confirmRotate() {
    const oldFate = disabled || graceDays === 0
      ? 'The current secret stops working immediately.'
      : `The current secret keeps working for ${graceDays} day${graceDays === 1 ? '' : 's'} (change this on your Profile page).`
    if (confirm(`Rotate “${k.name}”? A new secret is generated and shown once. ${oldFate}`)) rotate.mutate()
  }

  const rotateTitle = age.level === 'ok'
    ? `Rotate key (last rotated ${age.days === 0 ? 'today' : `${age.days} day${age.days === 1 ? '' : 's'} ago`})`
    : `Last rotated ${age.days} days ago — over ${age.level === 'critical' ? API_KEY_ROTATION_CRITICAL_DAYS : API_KEY_ROTATION_WARN_DAYS} days. ${ROTATION_ADVICE}`
  const rotateColor = age.level === 'critical'
    ? 'text-red-500 hover:text-red-700'
    : age.level === 'warn' ? 'text-amber-500 hover:text-amber-600' : 'text-gray-400 hover:text-gray-700'

  return (
    <li className={`border rounded-xl p-4 bg-white ${editing ? 'border-blue-300' : 'border-gray-200'}`}>
      <div className="flex items-start justify-between gap-3">
        <div className="min-w-0 flex-1">
          <div className="flex items-center gap-2 mb-1 flex-wrap">
            <MdKey className="text-gray-400" />
            <span className={`font-semibold truncate ${disabled ? 'text-gray-500' : 'text-gray-900'}`}>{k.name}</span>
            <span className="text-xs font-mono text-gray-400 truncate">{k.key_prefix}</span>
            {k.revoked_at && (
              <span className="px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider bg-red-100 text-red-700 rounded">Revoked</span>
            )}
            {active && disabled && (
              <span
                className="px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider bg-gray-200 text-gray-700 rounded"
                title={k.disabled_via === 'api' ? 'Paused through the API — can be resumed here or with /sfs/api-key/enable.' : 'Paused from this site — only this site can resume it.'}
              >
                Disabled
              </span>
            )}
            {overdue && (
              <span className="px-1.5 py-0.5 text-[10px] font-semibold uppercase tracking-wider bg-red-100 text-red-700 rounded" title="Past its rotation date. The secret keeps working for your grace window, then stops until the key is rotated.">
                Rotation overdue
              </span>
            )}
          </div>
          <div className="text-xs text-gray-500 mb-2">
            Created {formatMDY(k.created_at)}
            {k.last_used_at && ` • last used ${new Date(k.last_used_at).toLocaleString()}`}
            {active && (k.next_rotation_at ? ` • rotates ${formatMDY(k.next_rotation_at)}` : ' • never rotates')}
            {k.expires_at && ` • expires ${formatMDY(k.expires_at)}`}
            {` • ${k.rate_limit_per_min}/min`}
          </div>
          <ScopeList scopes={k.scopes ?? []} />
        </div>
        <div className="flex items-center gap-1 shrink-0">
          <button
            onClick={() => setInfoOpen((o) => !o)}
            title="Metrics & sample query"
            aria-label="Metrics and sample query"
            aria-expanded={infoOpen}
            className={`cursor-pointer bg-transparent border-0 p-1 transition-colors ${infoOpen ? 'text-blue-600' : 'text-gray-400 hover:text-gray-700'}`}
          >
            <MdInfoOutline className="text-lg" />
          </button>
          {active && (
            <>
              <button
                onClick={confirmRotate}
                disabled={rotate.isPending}
                title={rotateTitle}
                aria-label="Rotate key"
                className={`cursor-pointer bg-transparent border-0 p-1 transition-colors disabled:opacity-40 ${rotated ? 'text-blue-600' : rotateColor}`}
              >
                <MdRefresh className={`text-lg ${rotate.isPending ? 'animate-spin' : ''}`} />
              </button>
              <button
                onClick={onToggleDisabled}
                disabled={togglePending}
                title={disabled ? 'Resume key' : 'Pause key'}
                aria-label={disabled ? 'Resume key' : 'Pause key'}
                className={`cursor-pointer bg-transparent border-0 p-1 transition-colors disabled:opacity-40 ${disabled ? 'text-green-600 hover:text-green-700' : 'text-gray-400 hover:text-gray-700'}`}
              >
                {disabled ? <MdPlayArrow className="text-lg" /> : <MdPause className="text-lg" />}
              </button>
              <button
                onClick={onEdit}
                title="Edit key"
                aria-label="Edit key"
                aria-expanded={editing}
                className={`cursor-pointer bg-transparent border-0 p-1 transition-colors ${editing ? 'text-blue-600' : 'text-gray-400 hover:text-gray-700'}`}
              >
                <MdEdit className="text-lg" />
              </button>
              <button
                onClick={onRevoke}
                title="Revoke key"
                aria-label="Revoke key"
                className="text-red-500 hover:text-red-700 cursor-pointer bg-transparent border-0 p-1 transition-colors"
              >
                <MdDelete className="text-lg" />
              </button>
            </>
          )}
        </div>
      </div>

      {rotateError && <p className="text-xs text-red-500 m-0 mt-2">{rotateError}</p>}

      {rotated && <RotatedKeyPanel rotated={rotated} onDismiss={() => setRotated(null)} />}

      {editing && (
        <div className="mt-3 pt-3 border-t border-gray-100">
          <KeyForm
            initial={k}
            initialPrefix=""
            onCreated={() => {}}
            onUpdated={onUpdated}
            onCancel={onCloseEdit}
          />
        </div>
      )}

      {infoOpen && <KeyInfoPanel apiKey={k} />}
    </li>
  )
}

// RotatedKeyPanel shows a freshly rotated secret once, in the same code-block
// style as the sample query, plus how long the previous secret still works.
function RotatedKeyPanel({ rotated, onDismiss }: { rotated: RotatedAPIKey; onDismiss: () => void }) {
  const [copied, setCopied] = useState(false)
  const prev = rotated.previous_key
  const immediate = prev.grace_seconds <= 0
  return (
    <div className="mt-3 pt-3 border-t border-gray-100">
      <div className="flex items-center justify-between mb-1.5">
        <span className="text-xs font-semibold text-gray-700">New secret</span>
        <div className="flex items-center gap-1.5">
          <button
            onClick={() => copyText(rotated.raw_key, setCopied)}
            className="inline-flex items-center gap-1 text-xs px-2 py-1 border border-gray-200 rounded-md hover:bg-gray-50 cursor-pointer transition-colors"
          >
            {copied ? <MdCheck className="text-green-500" /> : <MdContentCopy />} Copy
          </button>
          <button
            onClick={onDismiss}
            title="I've saved it"
            aria-label="Dismiss"
            className="inline-flex items-center text-gray-400 hover:text-gray-700 bg-transparent border-0 p-1 cursor-pointer"
          >
            <MdClose />
          </button>
        </div>
      </div>
      <textarea
        readOnly
        value={rotated.raw_key}
        rows={1}
        onFocus={(e) => e.target.select()}
        className="w-full bg-gray-900 text-gray-100 text-[11px] font-mono rounded-lg p-3 resize-none focus:outline-none"
      />
      <p className="text-[11px] text-amber-700 m-0 mt-1 flex items-start gap-1">
        <MdWarning className="shrink-0 mt-px" />
        <span>
          This is the only time this secret is shown — copy it now.{' '}
          {immediate
            ? <>The previous secret (<code className="font-mono">sfs_{prev.key_prefix}_…</code>) stopped working immediately.</>
            : <>The previous secret (<code className="font-mono">sfs_{prev.key_prefix}_…</code>) keeps working until {formatMDYTime(prev.valid_until)}, and responses to it carry an <code className="font-mono">X-API-Key-Warning</code> header.</>}
        </span>
      </p>
    </div>
  )
}

const USAGE_WINDOWS: { value: APIKeyUsageWindow; label: string }[] = [
  { value: '15m', label: '15m' },
  { value: '30m', label: '30m' },
  { value: '1h', label: '1h' },
  { value: '12h', label: '12h' },
  { value: '24h', label: '24h' },
  { value: '48h', label: '48h' },
]

// KeyInfoPanel is the info button's panel: the invocation graph above the
// sample query.
function KeyInfoPanel({ apiKey: k }: { apiKey: APIKey }) {
  const [copied, setCopied] = useState(false)
  const [range, setRange] = useState<APIKeyUsageWindow>('1h')
  const usage = useQuery({
    queryKey: ['api-keys', k.id, 'usage', range],
    queryFn: () => getAPIKeyUsage(k.id, range),
    refetchInterval: 30_000,
  })
  const samples = useSampleFiles(k.scopes ?? [])
  const sample = sampleQueryText(k, samples)

  return (
    <div className="mt-3 pt-3 border-t border-gray-100 flex flex-col gap-4">
      <div>
        <div className="flex items-center justify-between mb-2 gap-2 flex-wrap">
          <span className="text-xs font-semibold text-gray-700">Invocations</span>
          <div role="radiogroup" aria-label="Time range" className="inline-flex border border-gray-200 rounded-md overflow-hidden">
            {USAGE_WINDOWS.map((w) => (
              <button
                key={w.value}
                type="button"
                role="radio"
                aria-checked={range === w.value}
                onClick={() => setRange(w.value)}
                className={`text-[11px] px-2 py-1 border-0 cursor-pointer transition-colors ${
                  range === w.value ? 'bg-blue-600 text-white' : 'bg-white text-gray-600 hover:bg-gray-50'
                }`}
              >
                {w.label}
              </button>
            ))}
          </div>
        </div>
        {usage.isLoading ? (
          <div className="h-[200px] flex items-center justify-center text-xs text-gray-400">Loading metrics…</div>
        ) : usage.isError || !usage.data ? (
          <p className="text-xs text-red-500 m-0">Couldn&rsquo;t load metrics.</p>
        ) : (
          <ApiKeyUsageChart points={usage.data.points} stepSeconds={usage.data.step_seconds} />
        )}
      </div>

      <div>
        <div className="flex items-center justify-between mb-1.5">
          <span className="text-xs font-semibold text-gray-700">Sample query</span>
          <button
            onClick={() => copyText(sample, setCopied)}
            className="inline-flex items-center gap-1 text-xs px-2 py-1 border border-gray-200 rounded-md hover:bg-gray-50 cursor-pointer transition-colors"
          >
            {copied ? <MdCheck className="text-green-500" /> : <MdContentCopy />} Copy
          </button>
        </div>
        <textarea
          readOnly
          value={sample}
          rows={sample.split('\n').length}
          onFocus={(e) => e.target.select()}
          className="w-full bg-gray-900 text-gray-100 text-[11px] font-mono rounded-lg p-3 resize-none focus:outline-none"
        />
        <p className="text-[11px] text-gray-400 m-0 mt-1">
          Replace <code className="font-mono">&lt;YOUR_SECRET&gt;</code> with the secret you saved when this key was created or last rotated — it can&rsquo;t be shown again.
          {Object.values(samples).some(Boolean) && ' Examples use real files under each scope.'}
        </p>
      </div>
    </div>
  )
}

interface SampleFile {
  key: string
  size: number
  contentType: string
}

// findSampleFile returns a real file directly under prefix (null when the
// folder doesn't exist or holds no files), so the sample query points at
// something the key can actually reach.
async function findSampleFile(prefix: string): Promise<SampleFile | null> {
  const segs = prefix.split('/').map((s) => s.trim()).filter(Boolean)
  let contents
  if (segs.length === 0) {
    contents = await listRoot({ fileLimit: 1, folderLimit: 1 })
  } else {
    const folder = await resolvePathToFolder(prefix)
    if (!folder) return null
    contents = await getFolder(folder.id, { fileLimit: 1, folderLimit: 1 })
  }
  const f = contents.files.items[0]
  if (!f) return null
  return { key: [...segs, f.name].join('/'), size: f.size_bytes, contentType: f.mime_type || 'application/octet-stream' }
}

// useSampleFiles resolves one sample file per distinct scope prefix.
function useSampleFiles(scopes: APIKeyScope[]): Record<string, SampleFile | null> {
  const prefixes = [...new Set(scopes.map((s) => s.path_prefix))]
  const { data } = useQuery({
    queryKey: ['api-keys', 'sample-files', prefixes],
    queryFn: async () => {
      const entries = await Promise.all(prefixes.map(async (p) => [p, await findSampleFile(p).catch(() => null)] as const))
      return Object.fromEntries(entries)
    },
    staleTime: 60_000,
  })
  return data ?? {}
}

// sampleQueryText builds copy-pasteable curl examples for every scope on an
// already-issued key. The raw secret is only ever shown once (at creation and
// at each rotation), so this substitutes a placeholder into the real
// `sfs_<prefix>_<secret>` token shape instead of the actual key.
function sampleQueryText(k: APIKey, samples: Record<string, SampleFile | null>): string {
  const placeholderKey = `sfs_${k.key_prefix}_<YOUR_SECRET>`
  const scopes = k.scopes ?? []
  if (scopes.length === 0) return 'This key has no scopes, so it cannot be used for requests.'
  return scopes
    .map((s) => sampleRequest(s.operation, s.path_prefix, placeholderKey, samples[s.path_prefix]))
    .join('\n\n')
}

function NewKeyBanner({
  issued, copied, onCopy, onDismiss,
}: { issued: IssuedAPIKey; copied: boolean; onCopy: () => void; onDismiss: () => void }) {
  const samples = useSampleFiles(issued.key.scopes ?? [])
  return (
    <div className="mb-6 border-2 border-amber-300 bg-amber-50 rounded-xl p-4">
      <div className="flex items-start gap-2 mb-3">
        <MdWarning className="text-amber-500 text-xl shrink-0 mt-0.5" />
        <div>
          <h2 className="text-sm font-semibold text-gray-900 m-0">Save this key now</h2>
          <p className="text-xs text-gray-600 m-0 mt-1">
            This is the only time the full key is shown. Store it somewhere safe — we only keep its hash on our servers.
          </p>
        </div>
      </div>
      <div className="flex items-stretch gap-2 mb-3">
        <input
          readOnly
          value={issued.raw_key}
          className="flex-1 px-3 py-2 text-sm font-mono border border-amber-300 rounded-lg bg-white text-gray-900"
        />
        <button
          onClick={onCopy}
          className="inline-flex items-center gap-1.5 px-3 py-2 text-sm border border-amber-300 bg-white rounded-lg hover:bg-amber-100 cursor-pointer transition-colors"
        >
          {copied ? <MdCheck className="text-green-500" /> : <MdContentCopy />} Copy
        </button>
      </div>

      {issued.key.scopes && issued.key.scopes.length > 0 && (
        <div className="mb-3">
          <p className="text-xs font-semibold text-gray-700 m-0 mb-2">Sample requests for this key&rsquo;s scopes</p>
          <div className="flex flex-col gap-2">
            {issued.key.scopes.map((s) => (
              <div key={s.id ?? `${s.operation}:${s.path_prefix}`}>
                <div className="flex items-center gap-1.5 mb-1">
                  <span className="px-1.5 py-0.5 text-[10px] font-mono uppercase rounded bg-blue-100 text-blue-700">{s.operation}</span>
                  <span className="text-[11px] font-mono text-gray-500">{s.path_prefix || '/'}</span>
                </div>
                <pre className="m-0 bg-gray-900 text-gray-100 text-[11px] rounded-lg p-3 overflow-x-auto whitespace-pre-wrap break-all">
                  {sampleRequest(s.operation, s.path_prefix, issued.raw_key, samples[s.path_prefix])}
                </pre>
              </div>
            ))}
          </div>
        </div>
      )}

      <button
        onClick={onDismiss}
        className="text-xs text-gray-500 hover:text-gray-700 bg-transparent border-0 p-0 cursor-pointer"
      >
        I&rsquo;ve saved it. Dismiss.
      </button>
    </div>
  )
}

// sampleRequest builds a copy-pasteable curl example for one scope, using the
// operation to pick the right SFS endpoint (see docs/sfs_api.md). It targets a
// real file under the scope's prefix when one exists (see findSampleFile),
// falling back to an example.txt placeholder inside the prefix.
function sampleRequest(op: APIKeyOperation, prefix: string, rawKey: string, sample?: SampleFile | null): string {
  const base = `${APP_DOMAIN}/api/v1/sfs/buckets/me`
  const cleanPrefix = prefix.replace(/\/+$/, '')
  const path = sample?.key ?? (cleanPrefix ? `${cleanPrefix}/example.txt` : 'example.txt')
  const key = JSON.stringify(path)
  switch (op) {
    case 'write':
      return `curl -X POST ${base}/put \\\n  -H "Authorization: Bearer ${rawKey}" \\\n  -d '{"key":${key},"content_type":${JSON.stringify(sample?.contentType ?? 'text/plain')},"size_bytes":${sample?.size ?? 12}}'`
    case 'read':
      return `curl -X POST ${base}/get \\\n  -H "Authorization: Bearer ${rawKey}" \\\n  -d '{"key":${key}}'`
    case 'delete':
      return `curl -X POST ${base}/delete \\\n  -H "Authorization: Bearer ${rawKey}" \\\n  -d '{"key":${key}}'`
    case 'list':
      return `curl -X POST ${base}/list \\\n  -H "Authorization: Bearer ${rawKey}" \\\n  -d '{"prefix":${JSON.stringify(prefix)}}'`
  }
}

function ScopeList({ scopes }: { scopes: APIKeyScope[] }) {
  if (scopes.length === 0) {
    return <p className="text-xs text-gray-400 m-0">No scopes (key cannot be used).</p>
  }
  // Collapse groups covering all four base operations into one "all
  // actions" row — same grouping the form uses — so a key granted full
  // access to a prefix doesn't show as four near-identical lines.
  const grouped = collapseScopesForEdit(scopes)
  return (
    <ul className="list-none p-0 m-0 flex flex-col gap-1.5">
      {grouped.map((s) => {
        const meta = OPERATION_META[s.operation]
        const Icon = meta.icon
        return (
          <li key={`${s.operation}:${s.path_prefix}:${s.drive_id ?? ''}`} className="flex flex-wrap items-center gap-1.5 text-xs">
            <span className={`inline-flex items-center gap-1 px-1.5 py-0.5 font-medium rounded ${meta.badgeClass}`}>
              <Icon className="text-[13px]" /> {meta.label}
            </span>
            <span className="font-mono text-gray-500">{s.path_prefix || '/'}</span>
            <ScopeInfraBadges pathPrefix={s.path_prefix} pinnedDriveId={s.drive_id ?? null} />
          </li>
        )
      })}
    </ul>
  )
}

// ScopeInfraBadges shows the server/tier a scope lands on: its pinned drive
// when it has one, else its prefix's folder drive (best-effort — see
// resolvePathToFolder), matching the creation form's badges.
function ScopeInfraBadges({ pathPrefix, pinnedDriveId }: { pathPrefix: string; pinnedDriveId: string | null }) {
  const { data: folder } = useQuery({
    queryKey: ['folders', 'resolve-prefix', pathPrefix],
    queryFn: () => resolvePathToFolder(pathPrefix),
    enabled: !pinnedDriveId,
  })
  return <ApiKeyInfraBadges driveId={pinnedDriveId ?? folder?.drive_id ?? null} />
}

// ScopeDraft carries an optional resolved Folder alongside the scope, purely
// so the form can show infra badges without a second round-trip lookup right
// after picking. operation is LocalOperation so a row can hold the form-only
// 'all actions' value — see scopesToPayload/collapseScopesForEdit.
interface ScopeDraft extends LocalScope {
  _folder?: Folder | null
}

// OperationPicker replaces a native <select> for choosing a scope's
// operation with a styled dropdown that matches the rest of the app's
// popovers (see DriveInfoButton in _auth.client/index.tsx for the same
// button+floating-panel+outside-click pattern) instead of the browser's
// unstyleable native option list. Includes the 'all actions' star option.
function OperationPicker({ value, onChange }: { value: LocalOperation; onChange: (op: LocalOperation) => void }) {
  const [open, setOpen] = useState(false)
  const ref = useRef<HTMLDivElement>(null)
  const meta = OPERATION_META[value]
  const Icon = meta.icon

  useEffect(() => {
    if (!open) return
    function handleOutsideClick(e: MouseEvent) {
      if (ref.current && !ref.current.contains(e.target as Node)) setOpen(false)
    }
    document.addEventListener('mousedown', handleOutsideClick)
    return () => document.removeEventListener('mousedown', handleOutsideClick)
  }, [open])

  return (
    <div ref={ref} className="relative shrink-0">
      <button
        type="button"
        onClick={() => setOpen((o) => !o)}
        className="inline-flex items-center gap-1.5 border border-gray-200 rounded-lg pl-2 pr-1.5 py-1.5 text-sm bg-white hover:border-gray-300 cursor-pointer"
      >
        <Icon className={value === 'all' ? 'text-amber-500' : 'text-gray-400'} />
        {meta.label}
        <MdKeyboardArrowDown className="text-gray-400" />
      </button>
      {open && (
        <div className="absolute z-20 top-full left-0 mt-1 w-40 border border-gray-200 rounded-lg bg-white shadow-lg overflow-hidden py-1">
          {OPERATION_PICKER_OPTIONS.map((op) => {
            const optMeta = OPERATION_META[op]
            const OptIcon = optMeta.icon
            const selected = op === value
            return (
              <button
                key={op}
                type="button"
                onClick={() => { onChange(op); setOpen(false) }}
                className={`w-full flex items-center gap-2 px-2.5 py-1.5 text-xs text-left cursor-pointer bg-transparent border-0 ${
                  selected ? 'bg-blue-50 text-blue-700 font-medium' : 'text-gray-700 hover:bg-gray-50'
                } ${op === 'all' ? 'border-t border-gray-100 mt-1 pt-2' : ''}`}
              >
                <OptIcon className={op === 'all' ? 'text-amber-500' : 'text-gray-400'} />
                {optMeta.label}
                {selected && <MdCheck className="ml-auto text-blue-600" />}
              </button>
            )
          })}
        </div>
      )}
    </div>
  )
}

// Default rotation for a new key: the recommended cadence.
const DEFAULT_ROTATION_DAYS = API_KEY_ROTATION_WARN_DAYS

function KeyForm({
  initial, initialPrefix, onCreated, onUpdated, onCancel,
}: {
  initial: APIKey | null
  initialPrefix: string
  onCreated: (k: IssuedAPIKey) => void
  onUpdated: () => void
  onCancel: () => void
}) {
  const isEdit = initial !== null
  const [name, setName] = useState(initial?.name ?? '')
  const [rotationDays, setRotationDays] = useState<number>(initial ? initial.rotation_interval_days : DEFAULT_ROTATION_DAYS)
  const [rateLimit, setRateLimit] = useState<number>(initial?.rate_limit_per_min ?? API_KEY_DEFAULT_RATE_LIMIT_PER_MIN)
  const [notifyOnRotation, setNotifyOnRotation] = useState(initial?.notify_on_rotation ?? true)
  const [weeklyUsage, setWeeklyUsage] = useState(initial?.weekly_usage_email ?? false)
  const [rateLimitAlert, setRateLimitAlert] = useState(initial?.rate_limit_alert ?? false)
  const [scopes, setScopes] = useState<ScopeDraft[]>(
    initial?.scopes && initial.scopes.length > 0
      ? collapseScopesForEdit(initial.scopes)
      : [{ operation: 'read', path_prefix: initialPrefix }],
  )
  const [error, setError] = useState<string | null>(null)
  const { data: servers } = useMyServers()

  // Best-effort seed each scope's badge from its persisted prefix when
  // editing — folder ids aren't stored on the scope itself.
  useEffect(() => {
    if (!isEdit) return
    let cancelled = false
    scopes.forEach((s, i) => {
      if (s._folder !== undefined) return
      resolvePathToFolder(s.path_prefix).then((folder) => {
        if (cancelled) return
        setScopes((prev) => prev.map((p, j) => (j === i ? { ...p, _folder: folder } : p)))
      }).catch(() => {})
    })
    return () => { cancelled = true }
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isEdit])

  const payload = () => ({
    name: name.trim(),
    scopes: scopesToPayload(scopes),
    rotation_days: rotationDays,
    rate_limit_per_min: rateLimit,
    notify_on_rotation: notifyOnRotation,
    weekly_usage_email: weeklyUsage,
    rate_limit_alert: rateLimitAlert,
  })

  const createMutation = useMutation({
    mutationFn: () => createAPIKey(payload()),
    onSuccess: onCreated,
    onError: (err) => setError(err instanceof Error ? err.message : 'Failed'),
  })

  const updateMutation = useMutation({
    mutationFn: () => updateAPIKey(initial!.id, payload()),
    onSuccess: onUpdated,
    onError: (err) => setError(err instanceof Error ? err.message : 'Failed'),
  })

  const mutation = isEdit ? updateMutation : createMutation

  function updateScope(i: number, patch: Partial<ScopeDraft>) {
    setScopes((prev) => prev.map((s, j) => (j === i ? { ...s, ...patch } : s)))
  }

  // Unchanged interval keeps the key's current schedule (the server only
  // moves the date when the interval changes); a new value counts from today.
  const nextRotation: Date | null = isEdit && rotationDays === initial!.rotation_interval_days
    ? (initial!.next_rotation_at ? new Date(initial!.next_rotation_at) : null)
    : rotationDays > 0 ? new Date(Date.now() + rotationDays * DAY_MS) : null
  const longLived = rotationDays === 0 || rotationDays > API_KEY_LONG_LIVED_DAYS

  return (
    <form
      onSubmit={(e) => { e.preventDefault(); if (!name.trim() || scopes.length === 0) return; setError(null); mutation.mutate() }}
      className="flex flex-col gap-4"
    >
      <h2 className="text-sm font-semibold text-gray-900 m-0">{isEdit ? `Edit “${initial!.name}”` : 'New API key'}</h2>
      <label className="flex flex-col gap-1">
        <span className="text-xs font-medium text-gray-500">Name</span>
        <input
          required
          value={name}
          onChange={(e) => setName(e.target.value)}
          placeholder="e.g. backup-script (prod)"
          className="border border-gray-200 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
        />
      </label>
      <div>
        <label className="block text-xs font-medium text-gray-500 mb-1">Scopes</label>
        <div className="flex flex-col gap-3">
          {scopes.map((s, i) => {
            const folderDrive = s._folder !== undefined ? (s._folder?.drive_id ?? null) : undefined
            const driveId = s.drive_id ?? folderDrive
            return (
              <div key={i} className="flex flex-col gap-1.5">
                <div className="flex items-center gap-2">
                  <OperationPicker
                    value={s.operation}
                    onChange={(operation) => updateScope(i, { operation })}
                  />
                  <FolderPrefixPicker
                    value={s.path_prefix}
                    onSelect={(prefix, folder) => updateScope(i, { path_prefix: prefix, _folder: folder })}
                  />
                  {scopes.length > 1 && (
                    <button
                      type="button"
                      onClick={() => setScopes((prev) => prev.filter((_, j) => j !== i))}
                      className="text-red-400 hover:text-red-600 bg-transparent border-0 p-1 cursor-pointer shrink-0"
                      title="Remove scope"
                    >
                      <MdDelete />
                    </button>
                  )}
                </div>
                {servers && servers.length > 0 && (
                  <div className="pl-1 flex items-center gap-1.5">
                    <ApiKeyInfraBadges driveId={driveId ?? null} />
                    {s.drive_id && (
                      <button
                        type="button"
                        onClick={() => updateScope(i, { drive_id: null })}
                        title="This scope is pinned to this storage node and speed (set through the API). Unpin it to follow the folder's own drive."
                        className="text-[10px] text-gray-400 hover:text-gray-600 bg-transparent border-0 p-0 cursor-pointer underline"
                      >
                        pinned · unpin
                      </button>
                    )}
                  </div>
                )}
              </div>
            )
          })}
        </div>
        <button
          type="button"
          onClick={() => setScopes((prev) => [...prev, { operation: 'read', path_prefix: '' }])}
          className="mt-2 inline-flex items-center gap-1 text-xs text-blue-600 hover:underline bg-transparent border-0 p-0 cursor-pointer"
        >
          <MdAdd /> Add scope
        </button>
      </div>
      <div className="flex flex-col gap-1.5">
        <label className="flex items-center gap-2 flex-wrap">
          <span className="text-xs font-medium text-gray-500 shrink-0">Rotates in (days from today)</span>
          <input
            type="number"
            min={0}
            max={API_KEY_MAX_ROTATION_DAYS}
            value={rotationDays}
            onChange={(e) => setRotationDays(Math.min(API_KEY_MAX_ROTATION_DAYS, Math.max(0, Math.floor(Number(e.target.value) || 0))))}
            className="w-24 border border-gray-200 rounded-lg px-3 py-1.5 text-sm"
          />
          <span className="text-xs text-gray-400">0 = never rotates, max {API_KEY_MAX_ROTATION_DAYS} (1 year)</span>
        </label>
        <p className="text-xs text-gray-600 m-0">
          {nextRotation
            ? <>Next rotation: <span className="font-mono font-medium">{formatMDY(nextRotation)}</span></>
            : 'This key never rotates.'}
        </p>
        {longLived && (
          <div className="flex items-start gap-2 rounded-lg border border-amber-200 bg-amber-50 px-3 py-2 text-xs text-amber-800">
            <MdWarning className="text-amber-500 shrink-0 mt-0.5" />
            <span>
              {rotationDays === 0 ? 'Keys that never rotate' : `Keys rotated less often than every ${API_KEY_LONG_LIVED_DAYS} days`} are
              long-lived credentials: a leaked secret stays useful to an attacker for as long as it lives. {ROTATION_ADVICE}
            </span>
          </div>
        )}
        <span className="text-[11px] text-gray-400">
          On the rotation date the current secret keeps working for your grace window (Profile → API key rotation), then stops until the key is rotated.
        </span>
      </div>
      <div className="flex flex-col gap-1.5">
        <div className="flex items-center justify-between">
          <span className="text-xs font-medium text-gray-500">Rate limit</span>
          <span className="text-xs font-mono text-gray-700">{rateLimit} req/min</span>
        </div>
        <input
          type="range"
          min={10}
          max={API_KEY_MAX_RATE_LIMIT_PER_MIN}
          step={10}
          value={rateLimit}
          onChange={(e) => setRateLimit(Number(e.target.value))}
          className="w-full accent-blue-600 cursor-pointer"
        />
        <span className="text-[11px] text-gray-400">
          Requests/minute this key may make against the SFS API. Global max: {API_KEY_MAX_RATE_LIMIT_PER_MIN}/min.
        </span>
      </div>
      <fieldset className="flex flex-col gap-2 border-0 p-0 m-0">
        <legend className="text-xs font-medium text-gray-500 mb-1 p-0">Email notifications</legend>
        <label className="flex items-start gap-2 text-sm text-gray-700 cursor-pointer">
          <input type="checkbox" checked={notifyOnRotation} onChange={(e) => setNotifyOnRotation(e.target.checked)} className="mt-0.5 cursor-pointer" />
          <span>
            When this key is rotated
            <span className="block text-[11px] text-gray-400">Includes a one-click link to disable the key if you didn&rsquo;t rotate it, and a reminder before its rotation date.</span>
          </span>
        </label>
        <label className="flex items-start gap-2 text-sm text-gray-700 cursor-pointer">
          <input type="checkbox" checked={weeklyUsage} onChange={(e) => setWeeklyUsage(e.target.checked)} className="mt-0.5 cursor-pointer" />
          <span>
            Weekly usage metrics
            <span className="block text-[11px] text-gray-400">Reads, writes, deletes, and throttled requests for the past 7 days.</span>
          </span>
        </label>
        <label className="flex items-start gap-2 text-sm text-gray-700 cursor-pointer">
          <input type="checkbox" checked={rateLimitAlert} onChange={(e) => setRateLimitAlert(e.target.checked)} className="mt-0.5 cursor-pointer" />
          <span>
            When this key exceeds its rate limit
            <span className="block text-[11px] text-gray-400">At most one alert per hour.</span>
          </span>
        </label>
      </fieldset>
      {error && <p className="text-xs text-red-500 m-0">{error}</p>}
      <div className="flex justify-end gap-2">
        <button
          type="button"
          onClick={onCancel}
          className="px-3 py-2 text-sm text-gray-600 hover:bg-gray-50 rounded-lg border border-gray-200 cursor-pointer transition-colors"
        >
          Cancel
        </button>
        <button
          type="submit"
          disabled={mutation.isPending || !name.trim() || scopes.length === 0}
          className="px-4 py-2 text-sm bg-blue-600 hover:bg-blue-700 text-white rounded-lg font-medium disabled:opacity-40 cursor-pointer transition-colors"
        >
          {mutation.isPending ? (isEdit ? 'Saving…' : 'Creating…') : (isEdit ? 'Save changes' : 'Create key')}
        </button>
      </div>
    </form>
  )
}

const GUIDE_STEPS: { title: string; body: ReactNode }[] = [
  {
    title: 'What are API keys for?',
    body: (
      <>
        <p className="m-0 mb-3">
          API keys give scripts, backup tools, or your own apps programmatic, S3-style access to
          your Apollo SFS storage — the same encrypted files and quota you see here, just reachable
          without a browser.
        </p>
        <p className="m-0">
          Each key is scoped: you choose exactly which operations (
          <code className="font-mono text-xs bg-gray-100 px-1 py-0.5 rounded">read</code>,{' '}
          <code className="font-mono text-xs bg-gray-100 px-1 py-0.5 rounded">write</code>,{' '}
          <code className="font-mono text-xs bg-gray-100 px-1 py-0.5 rounded">list</code>,{' '}
          <code className="font-mono text-xs bg-gray-100 px-1 py-0.5 rounded">delete</code>) it can
          perform and on which folder — from read-only access to a single subfolder up to full
          control of your whole account.
        </p>
      </>
    ),
  },
  {
    title: 'Create a key',
    body: (
      <>
        <p className="m-0 mb-3">
          Click <span className="font-medium">New key</span>, give it a name, and add one or more
          scopes — an operation plus a path prefix. Browse into a folder to scope a key to it, or
          leave it at the root to cover your whole bucket. You can also set how often the key
          rotates, a requests-per-minute limit, and which emails you want about it.
        </p>
        <p className="m-0 rounded-lg bg-amber-50 border border-amber-200 px-3 py-2 text-amber-800">
          The full key is shown exactly once, right after creation. Copy it somewhere safe — the
          server only ever stores its hash.
        </p>
      </>
    ),
  },
  {
    title: 'Use your key',
    body: (
      <>
        <p className="m-0 mb-3">
          Send it as a bearer token on every request to{' '}
          <code className="font-mono text-xs bg-gray-100 px-1 py-0.5 rounded">/api/v1/sfs/buckets/me/…</code>:
        </p>
        <pre className="m-0 mb-3 bg-gray-900 text-gray-100 text-xs rounded-lg p-3 overflow-x-auto">
{`curl -X POST ${APP_DOMAIN}/api/v1/sfs/buckets/me/list \\
  -H "Authorization: Bearer sfs_<prefix>_<secret>" \\
  -d '{"prefix":"photos"}'`}
        </pre>
        <p className="m-0">
          Endpoints cover upload, download, delete, list, and move — each request is checked
          against the scopes on the key you send.
        </p>
      </>
    ),
  },
  {
    title: 'Manage & revoke',
    body: (
      <>
        <p className="m-0 mb-3">
          Every key you&rsquo;ve issued is listed on this page with its scopes, last-used date, and
          next rotation. Open <MdInfoOutline className="inline align-text-bottom" /> for its usage
          graph, edit it to change its rules, and rotate it with{' '}
          <MdRefresh className="inline align-text-bottom" /> — the old secret keeps working for
          your grace window (set on your Profile page) so you can switch over. Rotate at least
          every {API_KEY_ROTATION_WARN_DAYS} days; the button turns yellow, then red, as a key ages.
          Pause a key with <MdPause className="inline align-text-bottom" /> to stop it instantly
          without losing it, or revoke it if it&rsquo;s no longer needed.
        </p>
        <p className="m-0">
          Lost the secret? There&rsquo;s no way to recover it — rotate the key to get a new one. You can reopen this guide anytime with the <MdInfoOutline className="inline align-text-bottom" /> button above.
        </p>
      </>
    ),
  },
]

function ApiKeyGuideModal({ onClose }: { onClose: () => void }) {
  const [step, setStep] = useState(0)
  const isLastStep = step === GUIDE_STEPS.length - 1

  useEffect(() => {
    const handler = (e: KeyboardEvent) => { if (e.key === 'Escape') onClose() }
    document.addEventListener('keydown', handler)
    return () => document.removeEventListener('keydown', handler)
  }, [onClose])

  return (
    <div
      onClick={onClose}
      className="fixed inset-0 bg-black/60 flex items-center justify-center z-50 p-4"
    >
      <div
        onClick={(e) => e.stopPropagation()}
        className="bg-white rounded-xl shadow-xl w-full max-w-lg flex flex-col max-h-[85vh]"
      >
        <div className="flex items-center justify-between px-6 py-4 border-b border-gray-200 shrink-0">
          <h2 className="text-base font-semibold text-gray-900 m-0">
            {GUIDE_STEPS[step].title}
          </h2>
          <button
            onClick={onClose}
            className="text-gray-400 hover:text-gray-600 transition-colors cursor-pointer bg-transparent border-0 p-1"
            aria-label="Close"
          >
            <MdClose className="text-xl" />
          </button>
        </div>

        <div className="overflow-y-auto px-6 py-5 text-sm text-gray-700 leading-relaxed">
          <p className="text-xs text-gray-400 m-0 mb-3">
            Step {step + 1} of {GUIDE_STEPS.length}
          </p>
          {GUIDE_STEPS[step].body}
        </div>

        <div className="flex items-center justify-between px-6 py-4 border-t border-gray-200 shrink-0">
          <div className="flex items-center gap-1.5">
            {GUIDE_STEPS.map((_, i) => (
              <span
                key={i}
                className={`w-1.5 h-1.5 rounded-full ${i === step ? 'bg-blue-600' : 'bg-gray-200'}`}
              />
            ))}
          </div>
          <div className="flex gap-2">
            {step > 0 && (
              <button
                onClick={() => setStep((s) => s - 1)}
                className="px-3 py-2 text-sm text-gray-600 hover:bg-gray-50 rounded-lg border border-gray-200 cursor-pointer transition-colors"
              >
                Back
              </button>
            )}
            <button
              onClick={() => (isLastStep ? onClose() : setStep((s) => s + 1))}
              className="px-4 py-2 text-sm bg-blue-600 hover:bg-blue-700 text-white rounded-lg font-medium cursor-pointer transition-colors"
            >
              {isLastStep ? 'Got it' : 'Next'}
            </button>
          </div>
        </div>
      </div>
    </div>
  )
}
