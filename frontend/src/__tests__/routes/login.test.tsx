import React from 'react'
import { render, screen, fireEvent, act } from '@testing-library/react'
import '@testing-library/jest-dom'

// mock-prefixed vars are hoisted safely by jest's babel transform
const mockNavigate = jest.fn()
const mockLogin = jest.fn()
const mockNotify = jest.fn()
const mockCreateHandoff = jest.fn()
const baseSearch = { social_error: undefined, link_provider: undefined, link_email: undefined, link_username: undefined, return: undefined }
let mockSearch: Record<string, unknown> = baseSearch
let mockIsAuthenticated = false

jest.mock('@tanstack/react-router', () => {
  const R = require('react')
  return {
    createFileRoute: () => (opts: any) => ({ options: opts }),
    Link: ({ children, to, className }: any) =>
      R.createElement('a', { href: to, className }, children),
    useNavigate: () => mockNavigate,
    useSearch: () => mockSearch,
  }
})

jest.mock('../../auth', () => ({
  useAuth: () => ({ login: mockLogin, isAuthenticated: mockIsAuthenticated }),
}))

jest.mock('../../context/NotificationContext', () => ({
  useNotification: () => ({ notify: mockNotify }),
}))

jest.mock('../../api/auth', () => ({
  forgotPassword: jest.fn().mockResolvedValue(undefined),
  resetPassword: jest.fn().mockResolvedValue(undefined),
  createHandoff: (...a: unknown[]) => mockCreateHandoff(...a),
}))

import { Route } from '../../routes/login'

const Page = Route.options.component as React.ComponentType

function fillAndSubmit(username: string, password: string) {
  const form = screen.getByRole('button', { name: /sign in/i }).closest('form')!
  fireEvent.change(form.querySelector('input[autocomplete="username"]')!, {
    target: { value: username },
  })
  fireEvent.change(form.querySelector('input[autocomplete="current-password"]')!, {
    target: { value: password },
  })
  fireEvent.submit(form)
}

describe('Login page (/login)', () => {
  beforeEach(() => {
    mockNavigate.mockReset()
    mockLogin.mockReset()
  })

  test('renders username and password inputs', () => {
    const { container } = render(<Page />)
    expect(container.querySelector('input[autocomplete="username"]')).toBeInTheDocument()
    expect(container.querySelector('input[autocomplete="current-password"]')).toBeInTheDocument()
  })

  test('renders sign-in submit button', () => {
    render(<Page />)
    expect(screen.getByRole('button', { name: 'Sign in' })).toBeInTheDocument()
  })

  test('shows heading', () => {
    render(<Page />)
    expect(screen.getByRole('heading', { name: /sign in/i })).toBeInTheDocument()
  })

  test('calls login with entered credentials on submit', async () => {
    mockLogin.mockResolvedValue('admin')
    render(<Page />)
    await act(async () => fillAndSubmit('alice', 'secret'))
    expect(mockLogin).toHaveBeenCalledWith('alice', 'secret')
  })

  test('shows error message on failed login', async () => {
    mockLogin.mockResolvedValue('fail')
    render(<Page />)
    await act(async () => fillAndSubmit('alice', 'wrong'))
    expect(screen.getByText(/invalid username or password/i)).toBeInTheDocument()
  })

  test('navigates to /admin/users on admin login', async () => {
    mockLogin.mockResolvedValue('admin')
    render(<Page />)
    await act(async () => fillAndSubmit('admin', 'pass'))
    expect(mockNavigate).toHaveBeenCalledWith({ to: '/admin/users' })
  })

  test('navigates to /client on client login', async () => {
    mockLogin.mockResolvedValue('client')
    render(<Page />)
    await act(async () => fillAndSubmit('user', 'pass'))
    expect(mockNavigate).toHaveBeenCalledWith(
      expect.objectContaining({ to: '/client' }),
    )
  })

  test('disables submit button while pending', async () => {
    // Never resolves so isPending stays true
    mockLogin.mockReturnValue(new Promise(() => {}))
    render(<Page />)
    act(() => fillAndSubmit('a', 'b'))
    expect(screen.getByRole('button', { name: /signing in/i })).toBeDisabled()
  })

  test('opens forgot-password modal', () => {
    render(<Page />)
    // The button is inside a <label>, so its accessible name comes from the label
    // rather than its own text — query by text content instead.
    fireEvent.click(screen.getByText('Forgot password?'))
    expect(screen.getByText(/reset your password/i)).toBeInTheDocument()
  })

  test('closes forgot-password modal via close button', () => {
    render(<Page />)
    fireEvent.click(screen.getByText('Forgot password?'))
    fireEvent.click(screen.getByRole('button', { name: /close/i }))
    expect(screen.queryByText(/reset your password/i)).not.toBeInTheDocument()
  })

  test('closes forgot-password modal by clicking backdrop', () => {
    render(<Page />)
    fireEvent.click(screen.getByText('Forgot password?'))
    const backdrop = document.querySelector('.fixed.inset-0') as HTMLElement
    fireEvent.click(backdrop)
    expect(screen.queryByText(/reset your password/i)).not.toBeInTheDocument()
  })
})


// ── Sign in elsewhere, then return (sub-application handoff) ─────────────────

describe('Login page — return to a sub-application', () => {
  const RETURN = 'https://budjit.apollo-sfs.com/auth/callback?next=%2Fgoals'
  const assign = jest.fn()
  const realLocation = window.location

  beforeEach(() => {
    mockNavigate.mockReset()
    mockLogin.mockReset()
    mockNotify.mockReset()
    mockCreateHandoff.mockReset()
    assign.mockReset()
    sessionStorage.clear()
    mockSearch = { ...baseSearch, return: RETURN }
    mockIsAuthenticated = false
    Object.defineProperty(window, 'location', { configurable: true, value: { assign } })
  })
  afterAll(() => {
    mockSearch = baseSearch
    Object.defineProperty(window, 'location', { configurable: true, value: realLocation })
  })

  function redirectedTo(): URL {
    return new URL(assign.mock.calls[0][0])
  }

  test('password sign-in sends the browser back with a code instead of opening /client', async () => {
    mockLogin.mockResolvedValue('client')
    mockCreateHandoff.mockResolvedValue({ code: 'abc123' })
    render(<Page />)
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(mockCreateHandoff).toHaveBeenCalledWith('budjit')
    const target = redirectedTo()
    expect(target.origin + target.pathname).toBe('https://budjit.apollo-sfs.com/auth/callback')
    expect(target.searchParams.get('next')).toBe('/goals')
    expect(target.searchParams.get('code')).toBe('abc123')
    expect(mockNavigate).not.toHaveBeenCalled()
  })

  test('admins are returned too, not sent to the admin console', async () => {
    mockLogin.mockResolvedValue('admin')
    mockCreateHandoff.mockResolvedValue({ code: 'abc123' })
    render(<Page />)
    await act(async () => fillAndSubmit('root', 'pw'))
    expect(assign).toHaveBeenCalledTimes(1)
    expect(mockNavigate).not.toHaveBeenCalled()
  })

  test('already signed in: hands off immediately without showing the form submit', async () => {
    mockIsAuthenticated = true
    mockCreateHandoff.mockResolvedValue({ code: 'already' })
    await act(async () => { render(<Page />) })
    expect(redirectedTo().searchParams.get('code')).toBe('already')
    expect(mockCreateHandoff).toHaveBeenCalledTimes(1)
  })

  test('only one code is requested when the sign-in also flips isAuthenticated', async () => {
    mockLogin.mockResolvedValue('client')
    mockCreateHandoff.mockResolvedValue({ code: 'once' })
    const { rerender } = render(<Page />)
    await act(async () => fillAndSubmit('alice', 'pw'))
    mockIsAuthenticated = true // the `me` query updates right after login
    await act(async () => { rerender(<Page />) })
    expect(mockCreateHandoff).toHaveBeenCalledTimes(1)
  })

  test('a failed handoff shows a message and falls back to /client', async () => {
    mockLogin.mockResolvedValue('client')
    mockCreateHandoff.mockRejectedValue(new Error('403'))
    render(<Page />)
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(assign).not.toHaveBeenCalled()
    expect(mockNotify).toHaveBeenCalledWith('error', expect.stringMatching(/signed in to Apollo SFS/))
    expect(mockNavigate).toHaveBeenCalledWith(expect.objectContaining({ to: '/client' }))
  })

  test('social buttons remember the return target before leaving the page', () => {
    render(<Page />)
    fireEvent.click(screen.getByText('Sign in with Google'))
    expect(JSON.parse(sessionStorage.getItem('apollo_pending_handoff')!).url).toContain('budjit.apollo-sfs.com')
    sessionStorage.clear()
    fireEvent.click(screen.getByText('Sign in with Microsoft'))
    expect(sessionStorage.getItem('apollo_pending_handoff')).not.toBeNull()
  })

  test('after a failed social sign-in the remembered target is kept for the retry', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: RETURN, at: Date.now() }))
    mockSearch = { ...baseSearch, social_error: 'access_denied' } // callback dropped ?return=
    mockLogin.mockResolvedValue('client')
    mockCreateHandoff.mockResolvedValue({ code: 'retry' })
    render(<Page />)
    expect(sessionStorage.getItem('apollo_pending_handoff')).not.toBeNull()
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(redirectedTo().searchParams.get('code')).toBe('retry')
  })

  test('a plain /login visit discards a stale remembered target', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: RETURN, at: Date.now() }))
    mockSearch = baseSearch
    mockLogin.mockResolvedValue('client')
    render(<Page />)
    expect(sessionStorage.getItem('apollo_pending_handoff')).toBeNull()
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(mockCreateHandoff).not.toHaveBeenCalled()
    expect(mockNavigate).toHaveBeenCalledWith(expect.objectContaining({ to: '/client' }))
  })

  test.each([
    'https://budjit.apollo-sfs.com.evil.com/cb',
    'https://evilbudjit.apollo-sfs.com/cb',
    'http://budjit.apollo-sfs.com/cb',
    '//evil.com',
    'javascript:alert(1)',
    'https://budjit.apollo-sfs.com@evil.com/cb',
  ])('ignores an invalid return (%s): normal /client redirect, no handoff', async (bad) => {
    mockSearch = { ...baseSearch, return: bad }
    mockLogin.mockResolvedValue('client')
    render(<Page />)
    fireEvent.click(screen.getByText('Sign in with Google'))
    expect(sessionStorage.getItem('apollo_pending_handoff')).toBeNull()
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(mockCreateHandoff).not.toHaveBeenCalled()
    expect(assign).not.toHaveBeenCalled()
    expect(mockNavigate).toHaveBeenCalledWith(expect.objectContaining({ to: '/client' }))
  })

  test('tampered storage is not followed after a failed social sign-in', async () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: 'https://evil.com/cb', at: Date.now() }))
    mockSearch = { ...baseSearch, social_error: 'exchange_failed' }
    mockLogin.mockResolvedValue('client')
    render(<Page />)
    await act(async () => fillAndSubmit('alice', 'pw'))
    expect(mockCreateHandoff).not.toHaveBeenCalled()
    expect(mockNavigate).toHaveBeenCalledWith(expect.objectContaining({ to: '/client' }))
  })
})

describe('Login route — search validation and beforeLoad', () => {
  const validate = Route.options.validateSearch as (s: Record<string, unknown>) => Record<string, unknown>

  test('keeps an allow-listed return and drops everything else', () => {
    expect(validate({ return: 'https://budjit.apollo-sfs.com/cb' }).return).toBe('https://budjit.apollo-sfs.com/cb')
    expect(validate({ return: 'https://budjit.apollo-sfs.com.evil.com/cb' }).return).toBeUndefined()
    expect(validate({ return: 42 }).return).toBeUndefined()
    expect(validate({}).return).toBeUndefined()
  })

  test('an already-signed-in visitor with a valid return stays on /login to be handed off; otherwise goes to /client', async () => {
    const beforeLoad = Route.options.beforeLoad as (a: any) => Promise<void>
    const ctx = { auth: { validateAuth: jest.fn().mockResolvedValue(true) } }
    await expect(beforeLoad({ context: ctx, search: { return: 'https://budjit.apollo-sfs.com/cb' } })).resolves.toBeUndefined()
    await expect(beforeLoad({ context: ctx, search: {} })).rejects.toBeDefined()
  })
})
