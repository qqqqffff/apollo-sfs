import { useEffect, useRef, useState } from 'react'
import { createFileRoute, redirect, useNavigate, useSearch } from '@tanstack/react-router'
import { MdClose } from 'react-icons/md'
import { useAuth } from '../auth'
import { forgotPassword } from '../api/auth'
import { post } from '../api/client'
import { socialLoginUrl } from '../utils/socialAuth'
import { useNotification } from '../context/NotificationContext'
import {
  clearPendingHandoff,
  completeHandoff,
  parseHandoffReturn,
  peekPendingHandoff,
  rememberPendingHandoff,
  type HandoffReturn,
} from '../utils/handoff'

interface LoginSearch {
  social_error: string | undefined
  link_provider: string | undefined
  link_email: string | undefined
  link_username: string | undefined
  // Sub-application callback URL to return to once signed in (e.g. Budj.It).
  // Optional so existing navigations to /login need not mention it. Only values
  // that pass parseHandoffReturn survive validateSearch.
  return?: string
}

export const Route = createFileRoute('/login')({
  validateSearch: (search: Record<string, unknown>): LoginSearch => ({
    social_error:   typeof search.social_error   === 'string' ? search.social_error   : undefined,
    link_provider:  typeof search.link_provider  === 'string' ? search.link_provider  : undefined,
    link_email:     typeof search.link_email     === 'string' ? search.link_email     : undefined,
    link_username:  typeof search.link_username  === 'string' ? search.link_username  : undefined,
    // Anything but an exact allow-listed https sub-app URL is dropped silently.
    return:         parseHandoffReturn(search.return) ? (search.return as string) : undefined,
  }),
  beforeLoad: async ({ context, search }) => {
    const result = await context.auth.validateAuth()
    if (result && result !== 'banned' && result !== 'suspended') {
      // Already signed in and asked to return to a sub-application: stay on the
      // page; the component performs the handoff (and falls back to /client).
      if (parseHandoffReturn((search as LoginSearch).return)) return
      throw redirect({
        to: '/client',
        search: {
          file: undefined,
          folder: undefined
        }
      })
    }
  },
  component: RouteComponent,
})

const SOCIAL_ERROR_MESSAGES: Record<string, string> = {
  access_denied:    'Sign-in was cancelled.',
  exchange_failed:  'Could not complete sign-in. Please try again.',
  session_failed:   'Could not create session. Please try again.',
  missing_code:     'Sign-in failed. Please try again.',
}

function RouteComponent() {
  const navigate = useNavigate()
  const { social_error, link_provider, link_email, link_username, return: returnParam } = useSearch({ from: '/login' })
  const { login, isAuthenticated } = useAuth()
  const { notify } = useNotification()
  const [showForgot, setShowForgot] = useState(false)
  const [handingOff, setHandingOff] = useState(false)

  // Where to go back to after sign-in: the `return` param, or — when a social
  // sign-in failed/needs linking and bounced back here without it — the one
  // remembered before leaving (re-validated on read).
  const urlReturn = parseHandoffReturn(returnParam)
  const returnTarget: HandoffReturn | null =
    urlReturn ?? (social_error || link_provider ? peekPendingHandoff() : null)

  const handoffStarted = useRef(false)
  const goToApp = () => navigate({ to: '/client', search: { file: undefined, folder: undefined } })

  // Sends the browser back to the sub-application with a one-time code. If the
  // API refuses, say so here and carry on to Apollo's own home page.
  async function startHandoff(target: HandoffReturn) {
    if (handoffStarted.current) return
    handoffStarted.current = true
    setHandingOff(true)
    const result = await completeHandoff(target)
    if (!result.ok) {
      handoffStarted.current = false
      setHandingOff(false)
      notify('error', result.message)
      goToApp()
    }
  }

  // Already signed in when the page opened (beforeLoad let us stay): go straight back.
  useEffect(() => {
    if (isAuthenticated && urlReturn) void startHandoff(urlReturn)
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [isAuthenticated, returnParam])

  // A bare /login visit (no return, not mid social sign-in) drops any stale remembered target.
  useEffect(() => {
    if (!urlReturn && !social_error && !link_provider) clearPendingHandoff()
    // eslint-disable-next-line react-hooks/exhaustive-deps
  }, [])

  // Social sign-in leaves the page; remember where to come back to.
  function rememberReturnForSocial() {
    if (returnTarget) rememberPendingHandoff(returnTarget)
  }

  const socialErrorMessage = social_error
    ? (SOCIAL_ERROR_MESSAGES[social_error] ?? 'Sign-in failed. Please try again.')
    : null

  return (
    <div className="flex-1 bg-gray-50 flex items-center justify-center px-4 py-10">
      <div className="w-full max-w-sm">
        <div className="bg-white rounded-xl border border-gray-200 shadow-sm p-8">
          {handingOff ? (
            <p role="status" className="text-sm text-gray-600 text-center py-6">
              Signing you in&hellip;
            </p>
          ) : link_provider && link_email ? (
            <LinkAccountForm
              provider={link_provider}
              email={link_email}
              existingUsername={link_username}
            />
          ) : (
            <>
              <h1 className="text-xl font-semibold text-gray-900 mb-6">Sign in</h1>

              {socialErrorMessage && (
                <p className="mb-4 text-sm text-red-600 bg-red-50 border border-red-100 rounded-lg px-3 py-2">
                  {socialErrorMessage}
                </p>
              )}

              <SignInForm
                onSuccess={(role) => {
                  if (returnTarget) { void startHandoff(returnTarget); return }
                  if (role === 'admin') navigate({ to: '/admin/users' })
                  else navigate({ to: '/client', search: { file: undefined, folder: undefined } })
                }}
                login={login}
                onForgot={() => setShowForgot(true)}
              />

              <div className="mt-6 flex items-center gap-3">
                <div className="flex-1 h-px bg-gray-200" />
                <span className="text-xs text-gray-400">or continue with</span>
                <div className="flex-1 h-px bg-gray-200" />
              </div>

              <div className="mt-4 flex flex-col gap-3">
                <a
                  href={socialLoginUrl('google')}
                  onClick={rememberReturnForSocial}
                  className="flex items-center justify-center gap-2.5 px-4 py-2 rounded-lg border border-gray-200 bg-white hover:bg-gray-50 text-sm font-medium text-gray-700 transition-colors no-underline"
                >
                  <GoogleIcon className="w-4 h-4 shrink-0" />
                  Sign in with Google
                </a>
                <a
                  href={socialLoginUrl('apple')}
                  onClick={rememberReturnForSocial}
                  className="flex items-center justify-center gap-2.5 px-4 py-2 rounded-lg border border-gray-900 bg-gray-900 hover:bg-gray-800 text-sm font-medium text-white transition-colors no-underline"
                >
                  <AppleIcon className="w-4 h-4 shrink-0" />
                  Sign in with Apple
                </a>
                <a
                  href={socialLoginUrl('microsoft')}
                  onClick={rememberReturnForSocial}
                  className="flex items-center justify-center gap-2.5 px-4 py-2 rounded-lg border border-gray-200 bg-white hover:bg-gray-50 text-sm font-medium text-gray-700 transition-colors no-underline"
                >
                  <MicrosoftIcon className="w-4 h-4 shrink-0" />
                  Sign in with Microsoft
                </a>
              </div>
            </>
          )}
        </div>
      </div>

      {showForgot && <ForgotPasswordModal onClose={() => setShowForgot(false)} />}
    </div>
  )
}

// ── Sign-in form ──────────────────────────────────────────────────────────────

interface SignInFormProps {
  onSuccess: (role: 'admin' | 'client') => void
  login: (u: string, p: string) => Promise<'fail' | 'admin' | 'client' | 'nextStep' | 'banned' | 'suspended'>
  onForgot: () => void
}

function SignInForm({ onSuccess, login, onForgot }: SignInFormProps) {
  const [username, setUsername] = useState('')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [isPending, setIsPending] = useState(false)

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    setIsPending(true)
    const result = await login(username, password)
    setIsPending(false)
    if (result === 'admin' || result === 'client') {
      onSuccess(result)
    } else {
      setError('Invalid username or password')
    }
  }

  return (
    <form onSubmit={handleSubmit} className="flex flex-col gap-4">
      <label className="flex flex-col gap-1">
        <span className="text-sm font-medium text-gray-700">Username</span>
        <input
          tabIndex={1}
          value={username}
          onChange={(e) => setUsername(e.target.value)}
          autoComplete="username"
          required
          className="border border-gray-300 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
        />
      </label>
      <label className="flex flex-col gap-1">
        <span className="text-sm font-medium text-gray-700">Password</span>
        <input
          tabIndex={2}
          type="password"
          value={password}
          onChange={(e) => setPassword(e.target.value)}
          autoComplete="current-password"
          required
          className="border border-gray-300 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
        />
      </label>
      {error && <p className="text-sm text-red-500">{error}</p>}
      <button
        tabIndex={3}
        type="submit"
        disabled={isPending}
        className="mt-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg py-2 text-sm font-medium disabled:opacity-50 cursor-pointer transition-colors"
      >
        {isPending ? 'Signing in…' : 'Sign in'}
      </button>
      <button
        tabIndex={4}
        type="button"
        onClick={onForgot}
        className="text-xs text-blue-600 hover:text-blue-800 cursor-pointer bg-transparent border-0 p-0 transition-colors text-center"
      >
        Forgot password?
      </button>
    </form>
  )
}

// ── Link account form ─────────────────────────────────────────────────────────

const PROVIDER_LABEL: Record<string, string> = { google: 'Google', apple: 'Apple', microsoft: 'Microsoft' }

interface LinkAccountFormProps {
  provider: string
  email: string
  existingUsername?: string
}

function LinkAccountForm({ provider, email, existingUsername }: LinkAccountFormProps) {
  const navigate = useNavigate()
  const [username, setUsername] = useState(existingUsername ?? '')
  const [password, setPassword] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [isPending, setIsPending] = useState(false)

  const providerLabel = PROVIDER_LABEL[provider] ?? provider

  async function handleSubmit(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    setIsPending(true)
    try {
      await post('/auth/social/link', { username, password })
      navigate({ to: '/client', search: { file: undefined, folder: undefined } })
    } catch {
      setError('Incorrect username or password. Please try again.')
    } finally {
      setIsPending(false)
    }
  }

  return (
    <>
      <div className="mb-5">
        <h1 className="text-xl font-semibold text-gray-900 mb-1">Link your account</h1>
        <p className="text-sm text-gray-500">
          An account with <span className="font-medium text-gray-700">{email}</span> already
          exists. Enter your password to link it with {providerLabel} for future sign-ins.
        </p>
      </div>

      <form onSubmit={handleSubmit} className="flex flex-col gap-4">
        <label className="flex flex-col gap-1">
          <span className="text-sm font-medium text-gray-700">Username</span>
          <input
            value={username}
            onChange={(e) => setUsername(e.target.value)}
            autoComplete="username"
            required
            className="border border-gray-300 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
          />
        </label>
        <label className="flex flex-col gap-1">
          <span className="text-sm font-medium text-gray-700">Password</span>
          <input
            type="password"
            value={password}
            onChange={(e) => setPassword(e.target.value)}
            autoComplete="current-password"
            required
            autoFocus
            className="border border-gray-300 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
          />
        </label>
        {error && <p className="text-sm text-red-500">{error}</p>}
        <button
          type="submit"
          disabled={isPending}
          className="mt-1 bg-blue-600 hover:bg-blue-700 text-white rounded-lg py-2 text-sm font-medium disabled:opacity-50 cursor-pointer transition-colors"
        >
          {isPending ? 'Linking…' : `Link account & sign in`}
        </button>
      </form>

      <p className="mt-4 text-xs text-gray-400 text-center">
        Not you?{' '}
        <a href="/login" className="text-blue-600 hover:text-blue-800">
          Back to sign in
        </a>
      </p>
    </>
  )
}

// ── SVG Icons ─────────────────────────────────────────────────────────────────

function GoogleIcon({ className }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" aria-hidden="true">
      <path d="M22.56 12.25c0-.78-.07-1.53-.2-2.25H12v4.26h5.92c-.26 1.37-1.04 2.53-2.21 3.31v2.77h3.57c2.08-1.92 3.28-4.74 3.28-8.09z" fill="#4285F4" />
      <path d="M12 23c2.97 0 5.46-.98 7.28-2.66l-3.57-2.77c-.98.66-2.23 1.06-3.71 1.06-2.86 0-5.29-1.93-6.16-4.53H2.18v2.84C3.99 20.53 7.7 23 12 23z" fill="#34A853" />
      <path d="M5.84 14.09c-.22-.66-.35-1.36-.35-2.09s.13-1.43.35-2.09V7.07H2.18C1.43 8.55 1 10.22 1 12s.43 3.45 1.18 4.93l2.85-2.22.81-.62z" fill="#FBBC05" />
      <path d="M12 5.38c1.62 0 3.06.56 4.21 1.64l3.15-3.15C17.45 2.09 14.97 1 12 1 7.7 1 3.99 3.47 2.18 7.07l3.66 2.84c.87-2.6 3.3-4.53 6.16-4.53z" fill="#EA4335" />
    </svg>
  )
}

function AppleIcon({ className }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" fill="currentColor" aria-hidden="true">
      <path d="M17.05 20.28c-.98.95-2.05.8-3.08.35-1.09-.46-2.09-.48-3.24 0-1.44.62-2.2.44-3.06-.35C2.79 15.25 3.51 7.7 9.05 7.38c1.27.07 2.14.74 2.87.78 1.09-.21 2.13-.91 3.29-.84 1.39.1 2.44.63 3.13 1.57-2.87 1.72-2.19 5.45.37 6.59-.57 1.52-1.33 3.02-1.66 4.8zM12.03 7.25c-.15-2.23 1.66-4.07 3.74-4.25.29 2.58-2.34 4.5-3.74 4.25z" />
    </svg>
  )
}

function MicrosoftIcon({ className }: { className?: string }) {
  return (
    <svg className={className} viewBox="0 0 24 24" aria-hidden="true">
      <rect x="3" y="3" width="8.5" height="8.5" fill="#F25022" />
      <rect x="12.5" y="3" width="8.5" height="8.5" fill="#7FBA00" />
      <rect x="3" y="12.5" width="8.5" height="8.5" fill="#00A4EF" />
      <rect x="12.5" y="12.5" width="8.5" height="8.5" fill="#FFB900" />
    </svg>
  )
}

// ── Forgot / reset password modal ─────────────────────────────────────────────

// The modal only requests the link. Setting the new password happens on
// /reset-password, which the emailed link opens with the one-time token — so the
// reset can be finished in whichever browser opened the email, not just the tab
// that asked for it.
type ModalStep = 'request' | 'sent'

function ForgotPasswordModal({ onClose }: { onClose: () => void }) {
  const [step, setStep] = useState<ModalStep>('request')
  const [email, setEmail] = useState('')
  const [error, setError] = useState<string | null>(null)
  const [isPending, setIsPending] = useState(false)

  async function handleRequest(e: React.FormEvent) {
    e.preventDefault()
    setError(null)
    setIsPending(true)
    try {
      await forgotPassword(email)
      setStep('sent')
    } catch {
      setError('Could not send reset email. Please check the address and try again.')
    } finally {
      setIsPending(false)
    }
  }

  return (
    <div
      className="fixed inset-0 z-50 flex items-center justify-center bg-black/40 px-4"
      onClick={(e) => { if (e.target === e.currentTarget) onClose() }}
    >
      <div className="w-full max-w-sm bg-white rounded-xl border border-gray-200 shadow-xl p-8 relative">
        <button
          onClick={onClose}
          className="absolute top-4 right-4 text-gray-400 hover:text-gray-700 cursor-pointer bg-transparent border-0 p-0.5 transition-colors"
          aria-label="Close"
        >
          <MdClose className="text-xl" />
        </button>

        {step === 'request' && (
          <>
            <h2 className="text-lg font-semibold text-gray-900 mb-1">Reset your password</h2>
            <p className="text-sm text-gray-500 mb-5">
              Enter your account email and we'll send you a reset link.
            </p>
            <form onSubmit={handleRequest} className="flex flex-col gap-4">
              <label className="flex flex-col gap-1">
                <span className="text-sm font-medium text-gray-700">Email address</span>
                <input
                  type="email"
                  value={email}
                  onChange={(e) => setEmail(e.target.value)}
                  autoComplete="email"
                  required
                  className="border border-gray-300 rounded-lg px-3 py-2 text-sm focus:outline-none focus:ring-2 focus:ring-blue-500 focus:border-transparent"
                />
              </label>
              {error && <p className="text-sm text-red-500">{error}</p>}
              <button
                type="submit"
                disabled={isPending}
                className="bg-blue-600 hover:bg-blue-700 text-white rounded-lg py-2 text-sm font-medium disabled:opacity-50 cursor-pointer transition-colors"
              >
                {isPending ? 'Sending…' : 'Send reset link'}
              </button>
            </form>
          </>
        )}

        {step === 'sent' && (
          <div className="flex flex-col items-center text-center gap-4 py-2">
            <div className="w-12 h-12 rounded-full bg-green-100 flex items-center justify-center">
              <span className="text-green-600 text-2xl font-bold">✓</span>
            </div>
            <div>
              <h2 className="text-lg font-semibold text-gray-900 mb-1">Check your email</h2>
              <p className="text-sm text-gray-500">
                If <span className="font-medium text-gray-700">{email}</span> has an account, a reset
                link is on its way. The link works once and expires in 30 minutes.
              </p>
            </div>
            <button
              onClick={onClose}
              className="bg-blue-600 hover:bg-blue-700 text-white rounded-lg px-6 py-2 text-sm font-medium cursor-pointer transition-colors"
            >
              Back to sign in
            </button>
            <button
              type="button"
              onClick={() => { setStep('request'); setError(null) }}
              className="text-sm text-gray-500 hover:text-gray-700 cursor-pointer bg-transparent border-0 p-0 transition-colors"
            >
              Didn't get an email? Send again
            </button>
          </div>
        )}
      </div>
    </div>
  )
}
