import React from 'react'
import { render, screen, fireEvent, act, waitFor } from '@testing-library/react'
import '@testing-library/jest-dom'

const mockNavigate = jest.fn()
const mockLogoutMutate = jest.fn()

jest.mock('@tanstack/react-router', () => {
  const R = require('react')
  return {
    createFileRoute: () => (opts: any) => ({ options: opts }),
    Link: ({ children, to, className }: any) =>
      R.createElement('a', { href: to, className }, children),
    Outlet: () => R.createElement('div', { 'data-testid': 'outlet' }),
    useNavigate: () => mockNavigate,
    redirect: jest.fn(),
  }
})

const mockUseQuery = jest.fn()
const mockUseMutation = jest.fn()
const mockUseQueryClient = jest.fn()

jest.mock('@tanstack/react-query', () => ({
  ...jest.requireActual('@tanstack/react-query'),
  useQuery: (...args: any[]) => mockUseQuery(...args),
  useMutation: (...args: any[]) => mockUseMutation(...args),
  useQueryClient: () => mockUseQueryClient(),
}))

jest.mock('../../api/me', () => ({
  meQueryOptions: { queryKey: ['me'], queryFn: jest.fn() },
}))

const mockCreateHandoff = jest.fn()
jest.mock('../../api/auth', () => ({
  logout: jest.fn(),
  createHandoff: (...a: unknown[]) => mockCreateHandoff(...a),
}))

jest.mock('../../components/DeleteConfirmModal', () => ({
  clearSkipDeleteCookie: jest.fn(),
}))

const mockImpersonate = jest.fn()
const mockClearImpersonation = jest.fn()
let mockImpersonatedUser: any = null

jest.mock('../../context/ImpersonationContext', () => ({
  useImpersonation: () => ({
    impersonatedUser: mockImpersonatedUser,
    impersonate: mockImpersonate,
    clearImpersonation: mockClearImpersonation,
  }),
}))

jest.mock('../../context/NotificationContext', () => ({
  useNotification: () => ({ notify: jest.fn() }),
}))

jest.mock('../../api/admin', () => ({
  banUser: jest.fn(),
  suspendUser: jest.fn(),
  pardonUser: jest.fn(),
}))

jest.mock('../../components/BanSuspendModal', () => ({
  BanSuspendModal: () => null,
}))

jest.mock('../../context/OnboardingGuideContext', () => ({
  OnboardingGuideProvider: ({ children }: { children: React.ReactNode }) => children,
  useOnboardingGuide: () => ({ openGuide: jest.fn() }),
}))

import { Route } from '../../routes/_auth'

const Nav = Route.options.component as React.ComponentType

type UserPartial = { username?: string; is_admin?: boolean }

function renderNav(userOverrides: UserPartial = {}) {
  const user = userOverrides.username !== undefined ? {
    username: userOverrides.username,
    is_admin: userOverrides.is_admin ?? false,
  } : null

  mockUseQuery.mockReturnValue({ data: user })
  // _auth uses 4 mutations: logout, ban, suspend, pardon — return a stub for each call
  mockUseMutation.mockReturnValue({ mutate: mockLogoutMutate, isPending: false })
  mockUseQueryClient.mockReturnValue({ clear: jest.fn(), invalidateQueries: jest.fn() })

  return render(<Nav />)
}

describe('_auth layout nav', () => {
  beforeEach(() => {
    mockNavigate.mockReset()
    mockLogoutMutate.mockReset()
    mockImpersonate.mockReset()
    mockClearImpersonation.mockReset()
    mockImpersonatedUser = null
  })

  test('renders brand name', () => {
    renderNav({ username: 'alice' })
    expect(screen.getByText('Apollo SFS')).toBeInTheDocument()
  })

  test('renders Files link; Favorites/Shared moved into the files sidebar', () => {
    renderNav({ username: 'alice' })
    expect(screen.getByRole('link', { name: 'Files' })).toBeInTheDocument()
    // Favorites and Shared are now sub-pages of Files (rendered in the files
    // control panel), not top-level nav links.
    expect(screen.queryByRole('link', { name: 'Favorites' })).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Shared' })).not.toBeInTheDocument()
  })

  test('admin dropdown not shown for non-admin user', () => {
    renderNav({ username: 'alice', is_admin: false })
    expect(screen.queryByRole('button', { name: /^admin$/i })).not.toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Users' })).not.toBeInTheDocument()
  })

  test('admin nav links shown for admin user after opening the Admin menu', () => {
    renderNav({ username: 'admin', is_admin: true })
    fireEvent.click(screen.getByRole('button', { name: /^admin$/i }))
    expect(screen.getByRole('link', { name: 'Users' })).toBeInTheDocument()
    // Invitations and access requests are now combined under a single Requests page.
    expect(screen.getByRole('link', { name: 'Requests' })).toBeInTheDocument()
    expect(screen.queryByRole('link', { name: 'Invitations' })).not.toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Bans & Suspensions' })).toBeInTheDocument()
    expect(screen.getByRole('link', { name: 'Metrics' })).toBeInTheDocument()
  })

  test('shows username as a profile link', () => {
    renderNav({ username: 'alice' })
    expect(screen.getByRole('link', { name: 'alice' })).toBeInTheDocument()
  })

  test('renders the Outlet placeholder', () => {
    renderNav({ username: 'alice' })
    expect(screen.getByTestId('outlet')).toBeInTheDocument()
  })

  test('mobile menu is closed by default', () => {
    renderNav({ username: 'alice' })
    // Mobile links exist only inside the dropdown; when closed the dropdown is absent
    const mobileLinks = screen.queryAllByRole('link', { name: 'Files' })
    // Desktop link always exists; mobile dropdown adds a second one only when open
    expect(mobileLinks).toHaveLength(1)
  })

  test('clicking mobile toggle opens the dropdown', () => {
    renderNav({ username: 'alice' })
    const toggle = screen.getByRole('button', { name: /toggle navigation/i })
    fireEvent.click(toggle)
    // Now both the desktop and mobile versions of Files are in the DOM
    expect(screen.getAllByRole('link', { name: 'Files' })).toHaveLength(2)
  })

  test('clicking mobile toggle again closes the dropdown', () => {
    renderNav({ username: 'alice' })
    const toggle = screen.getByRole('button', { name: /toggle navigation/i })
    fireEvent.click(toggle)
    fireEvent.click(toggle)
    expect(screen.getAllByRole('link', { name: 'Files' })).toHaveLength(1)
  })

  test('sign out button calls logout mutation', () => {
    renderNav({ username: 'alice' })
    fireEvent.click(screen.getByRole('button', { name: /sign out/i }))
    expect(mockLogoutMutate).toHaveBeenCalledTimes(1)
  })

  test('impersonation badge not shown when no impersonated user', () => {
    renderNav({ username: 'alice' })
    expect(screen.queryByText('bob')).not.toBeInTheDocument()
  })

  test('impersonation badge shown when impersonating a user', () => {
    mockImpersonatedUser = { username: 'bob', email: 'bob@example.com' }
    renderNav({ username: 'alice' })
    expect(screen.getByText('bob')).toBeInTheDocument()
  })

  test('clicking impersonation badge calls clearImpersonation', () => {
    mockImpersonatedUser = { username: 'bob', email: 'bob@example.com' }
    renderNav({ username: 'alice' })
    fireEvent.click(screen.getByTitle(/exit impersonation/i))
    expect(mockClearImpersonation).toHaveBeenCalledTimes(1)
  })
})


describe('_auth layout — resuming a sign-in handoff after a social sign-in', () => {
  const RETURN = 'https://budjit.apollo-sfs.com/auth/callback'
  const assign = jest.fn()
  const realLocation = window.location

  beforeEach(() => {
    sessionStorage.clear()
    assign.mockReset()
    mockCreateHandoff.mockReset()
    Object.defineProperty(window, 'location', { configurable: true, value: { assign } })
  })
  afterAll(() => Object.defineProperty(window, 'location', { configurable: true, value: realLocation }))

  test('a remembered, valid return target is handed a code and the browser is sent back', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: RETURN, at: Date.now() }))
    mockCreateHandoff.mockResolvedValue({ code: 'from-social' })
    await act(async () => { renderNav({ username: 'alice' }) })
    await waitFor(() => expect(assign).toHaveBeenCalledTimes(1))
    const target = new URL(assign.mock.calls[0][0])
    expect(target.origin + target.pathname).toBe(RETURN)
    expect(target.searchParams.get('code')).toBe('from-social')
    expect(mockCreateHandoff).toHaveBeenCalledWith('budjit')
    expect(sessionStorage.getItem('apollo_pending_handoff')).toBeNull()
  })

  test('a tampered or expired target is ignored', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: 'https://evil.com/cb', at: Date.now() }))
    await act(async () => { renderNav({ username: 'alice' }) })
    expect(mockCreateHandoff).not.toHaveBeenCalled()
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: RETURN, at: Date.now() - 16 * 60_000 }))
    await act(async () => { renderNav({ username: 'alice' }) })
    expect(mockCreateHandoff).not.toHaveBeenCalled()
    expect(assign).not.toHaveBeenCalled()
  })

  test('nothing happens for a normal visit', async () => {
    await act(async () => { renderNav({ username: 'alice' }) })
    expect(mockCreateHandoff).not.toHaveBeenCalled()
  })

  test('if the API refuses, the user stays on Apollo SFS (no navigation away)', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: RETURN, at: Date.now() }))
    mockCreateHandoff.mockRejectedValue(new Error('403'))
    await act(async () => { renderNav({ username: 'alice' }) })
    await waitFor(() => expect(mockCreateHandoff).toHaveBeenCalled())
    expect(assign).not.toHaveBeenCalled()
    expect(screen.queryByText(/Signing you in/)).not.toBeInTheDocument()
  })
})
