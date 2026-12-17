import React from 'react'
import { act, render, screen, fireEvent, waitFor, within } from '@testing-library/react'
import '@testing-library/jest-dom'
import { QueryClient, QueryClientProvider } from '@tanstack/react-query'

let mockSearch: Record<string, string | undefined> = {}
const mockNavigate = jest.fn()

jest.mock('@tanstack/react-router', () => ({
  createFileRoute: () => (opts: any) => ({ options: opts }),
  useNavigate: () => mockNavigate,
  useSearch: () => mockSearch,
}))

jest.mock('../../../api/apiKeys', () => ({
  listAPIKeys: jest.fn(),
  createAPIKey: jest.fn(),
  updateAPIKey: jest.fn(),
  revokeAPIKey: jest.fn(),
  rotateAPIKey: jest.fn(),
  setAPIKeyDisabled: jest.fn(),
  getAPIKeyUsage: jest.fn(),
}))

jest.mock('../../../api/folders', () => ({
  listRoot: jest.fn(),
  getFolder: jest.fn(),
  resolvePathToFolder: jest.fn(),
}))

jest.mock('../../../api/me', () => ({
  meQueryOptions: { queryKey: ['me'], queryFn: () => Promise.resolve({ is_premium: true, is_admin: false }) },
  preferencesQueryOptions: { queryKey: ['preferences'], queryFn: () => Promise.resolve({ api_key_grace_days: 14 }) },
}))

jest.mock('../../../components/FolderPrefixPicker', () => ({
  FolderPrefixPicker: ({ value }: { value: string }) => <span>{value || '/'}</span>,
}))

jest.mock('../../../components/ApiKeyInfraBadges', () => ({
  ApiKeyInfraBadges: () => null,
  useMyServers: () => ({ data: [] }),
}))

import { Route } from '../../../routes/_auth.settings/api-keys'
import * as apiKeys from '../../../api/apiKeys'
import * as folders from '../../../api/folders'
import type { APIKey } from '../../../types/api'

const Page = Route.options.component as React.ComponentType
const DAY = 24 * 60 * 60 * 1000

function key(overrides: Partial<APIKey> = {}): APIKey {
  return {
    id: 'k1', username: 'u', name: 'backup', key_prefix: 'PFX', rate_limit_per_min: 300,
    created_at: new Date(Date.now() - 400 * DAY).toISOString(), last_used_at: null,
    expires_at: null, revoked_at: null,
    rotation_interval_days: 90, rotated_at: new Date(Date.now() - 10 * DAY).toISOString(),
    next_rotation_at: new Date(2027, 2, 1).toISOString(),
    disabled_at: null, disabled_via: null,
    notify_on_rotation: true, weekly_usage_email: false, rate_limit_alert: false,
    scopes: [{ operation: 'read', path_prefix: 'photos', drive_id: null }],
    ...overrides,
  }
}

// openEditor clicks a pencil and lets the editor's async folder lookup settle.
async function openEditor(pencil: HTMLElement) {
  fireEvent.click(pencil)
  await act(async () => {})
}

function renderPage(keys: APIKey[]) {
  ;(apiKeys.listAPIKeys as jest.Mock).mockResolvedValue({ items: keys })
  const client = new QueryClient({ defaultOptions: { queries: { retry: false } } })
  return render(<QueryClientProvider client={client}><Page /></QueryClientProvider>)
}

beforeEach(() => {
  jest.clearAllMocks()
  mockSearch = {}
  jest.spyOn(window, 'confirm').mockReturnValue(true)
  ;(folders.resolvePathToFolder as jest.Mock).mockResolvedValue(null)
  ;(apiKeys.getAPIKeyUsage as jest.Mock).mockResolvedValue({ window: '1h', step_seconds: 60, points: [] })
})

describe('API keys page', () => {
  it('shows the next rotation date on the card in mm-dd-yyyy', async () => {
    renderPage([key()])
    expect(await screen.findByText(/rotates 03-01-2027/)).toBeInTheDocument()
  })

  it.each([
    [10, 'text-gray-400', null],
    [100, 'text-amber-500', /over 90 days/],
    [200, 'text-red-500', /over 180 days/],
  ])('colors the rotate button for a key rotated %i days ago', async (days, cls, title) => {
    renderPage([key({ rotated_at: new Date(Date.now() - days * DAY).toISOString() })])
    const btn = await screen.findByRole('button', { name: 'Rotate key' })
    expect(btn.className).toContain(cls)
    if (title) {
      expect(btn.getAttribute('title')).toMatch(title)
      expect(btn.getAttribute('title')).toMatch(/encouraged to refresh API keys every 90 days/)
    }
  })

  it('opens the edit panel inside the edited key\'s card and highlights its pencil', async () => {
    renderPage([key(), key({ id: 'k2', name: 'other', key_prefix: 'P2' })])
    const cards = await screen.findAllByRole('listitem')
    const first = cards.find((c) => within(c).queryByText('backup'))!
    const pencil = within(first).getByRole('button', { name: 'Edit key' })
    expect(pencil.className).not.toContain('text-blue-600')
    await openEditor(pencil)
    expect(within(first).getByText('Edit “backup”')).toBeInTheDocument()
    expect(pencil.className).toContain('text-blue-600')
    expect(pencil).toHaveAttribute('aria-expanded', 'true')
  })

  it('warns about long-lived keys and previews the next rotation date', async () => {
    renderPage([key()])
    await openEditor(await screen.findByRole('button', { name: 'Edit key' }))
    const input = screen.getByRole('spinbutton')
    expect(screen.getByText('03-01-2027')).toBeInTheDocument() // unchanged interval keeps the date
    expect(screen.queryByText(/long-lived credentials/)).not.toBeInTheDocument()

    fireEvent.change(input, { target: { value: '0' } })
    expect(screen.getByText('This key never rotates.')).toBeInTheDocument()
    expect(screen.getByText(/long-lived credentials/)).toBeInTheDocument()

    fireEvent.change(input, { target: { value: '181' } })
    expect(screen.getByText(/long-lived credentials/)).toBeInTheDocument()

    fireEvent.change(input, { target: { value: '999' } })
    expect(input).toHaveValue(365)
  })

  it('submits rotation days and notification choices', async () => {
    ;(apiKeys.updateAPIKey as jest.Mock).mockResolvedValue(key())
    renderPage([key()])
    await openEditor(await screen.findByRole('button', { name: 'Edit key' }))
    fireEvent.change(screen.getByRole('spinbutton'), { target: { value: '30' } })
    fireEvent.click(screen.getByLabelText(/Weekly usage metrics/))
    fireEvent.click(screen.getByLabelText(/exceeds its rate limit/))
    fireEvent.click(screen.getByRole('button', { name: 'Save changes' }))
    await waitFor(() => expect(apiKeys.updateAPIKey).toHaveBeenCalled())
    expect((apiKeys.updateAPIKey as jest.Mock).mock.calls[0][1]).toMatchObject({
      rotation_days: 30, notify_on_rotation: true, weekly_usage_email: true, rate_limit_alert: true,
      scopes: [{ operation: 'read', path_prefix: 'photos', drive_id: null }],
    })
  })

  it('rotates a key and shows the new secret once with a copy button', async () => {
    ;(apiKeys.rotateAPIKey as jest.Mock).mockResolvedValue({
      raw_key: 'sfs_NEW_secret', key: key({ key_prefix: 'NEW' }),
      previous_key: { key_prefix: 'PFX', valid_until: new Date(2026, 11, 15, 9, 30).toISOString(), grace_days: 14, grace_seconds: 14 * 86400 },
    })
    renderPage([key()])
    fireEvent.click(await screen.findByRole('button', { name: 'Rotate key' }))
    expect(window.confirm).toHaveBeenCalledWith(expect.stringMatching(/keeps working for 14 days/))
    expect(await screen.findByDisplayValue('sfs_NEW_secret')).toBeInTheDocument()
    expect(screen.getByText('New secret')).toBeInTheDocument()
    expect(screen.getByText(/keeps working until 12-15-2026/)).toBeInTheDocument()
    expect(apiKeys.rotateAPIKey).toHaveBeenCalledWith('k1')
  })

  it('pauses and resumes a key from the button group', async () => {
    ;(apiKeys.setAPIKeyDisabled as jest.Mock).mockResolvedValue(key({ disabled_at: new Date().toISOString() }))
    renderPage([key()])
    fireEvent.click(await screen.findByRole('button', { name: 'Pause key' }))
    await waitFor(() => expect(apiKeys.setAPIKeyDisabled).toHaveBeenCalledWith('k1', true))
  })

  it('shows a disabled key with a resume button', async () => {
    renderPage([key({ disabled_at: new Date().toISOString(), disabled_via: 'web' })])
    expect(await screen.findByText('Disabled')).toBeInTheDocument()
    fireEvent.click(screen.getByRole('button', { name: 'Resume key' }))
    await waitFor(() => expect(apiKeys.setAPIKeyDisabled).toHaveBeenCalledWith('k1', false))
  })

  it('disables the key named by ?disable= after confirming (rotation email link)', async () => {
    mockSearch = { disable: 'k1' }
    ;(apiKeys.setAPIKeyDisabled as jest.Mock).mockResolvedValue(key({ disabled_at: new Date().toISOString() }))
    renderPage([key()])
    await waitFor(() => expect(apiKeys.setAPIKeyDisabled).toHaveBeenCalledWith('k1', true))
    expect(window.confirm).toHaveBeenCalledWith(expect.stringMatching(/Disable “backup”/))
  })

  it('builds the sample query from a real file under the scope, falling back to example.txt', async () => {
    ;(folders.resolvePathToFolder as jest.Mock).mockImplementation((p: string) =>
      Promise.resolve(p === 'photos' ? { id: 'f1', name: 'photos', drive_id: null } : null))
    ;(folders.getFolder as jest.Mock).mockResolvedValue({
      folder: null, subfolders: { items: [], next_token: '' },
      files: { items: [{ name: 'cat.jpg', size_bytes: 2048, mime_type: 'image/jpeg' }], next_token: '' },
    })
    renderPage([key({
      scopes: [
        { operation: 'read', path_prefix: 'photos', drive_id: null },
        { operation: 'write', path_prefix: 'missing', drive_id: null },
      ],
    })])
    fireEvent.click(await screen.findByRole('button', { name: 'Metrics and sample query' }))
    const textareas = await screen.findAllByRole('textbox')
    await waitFor(() => {
      const sample = (textareas[textareas.length - 1] as HTMLTextAreaElement).value
      expect(sample).toContain('"key":"photos/cat.jpg"')
      expect(sample).toContain('"key":"missing/example.txt"')
    })
    expect(screen.getByText('Invocations')).toBeInTheDocument()
    expect(apiKeys.getAPIKeyUsage).toHaveBeenCalledWith('k1', '1h')
    fireEvent.click(screen.getByRole('radio', { name: '48h' }))
    await waitFor(() => expect(apiKeys.getAPIKeyUsage).toHaveBeenCalledWith('k1', '48h'))
  })
})
