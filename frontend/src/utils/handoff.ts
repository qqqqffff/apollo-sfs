// "Sign in on Apollo SFS, then return" handoff for sub-applications (Budj.It).
//
// A sub-app without a session sends the visitor to
//   https://apollo-sfs.com/login?return=<its callback URL>
// Once they are signed in here we ask the API for a one-time code
// (POST /auth/handoff) and send the browser to <return>?code=<code>; the
// sub-app's backend redeems the code server-to-server. See docs/auth_handoff.md.
//
// `return` is attacker-controllable (anyone can craft a /login link), so it is
// validated against an exact allow-list before every use — when it is read from
// the URL, and again when it is read back from sessionStorage after a social
// sign-in round trip. Anything else is ignored silently (no open redirect).

import { createHandoff } from '../api/auth'
import { ApiError } from '../api/client'
import { SUB_APPS } from '../config/apps'

export interface HandoffReturn {
  /** The validated return URL (without the code). */
  url: string
  /** Handoff audience the API issues the code for, e.g. 'budjit'. */
  audience: string
}

// host -> audience, derived from the sub-app registry. Exact hosts only: no
// wildcards, no suffix matching, no ports.
function allowedTargets(): Map<string, string> {
  const m = new Map<string, string>()
  for (const app of SUB_APPS) {
    if (!app.handoffAudience) continue
    try {
      const u = new URL(app.url)
      if (u.protocol === 'https:') m.set(u.host, app.handoffAudience)
    } catch { /* malformed registry entry: ignore */ }
  }
  return m
}

const MAX_RETURN_LENGTH = 2048
// Whitespace, control characters and backslashes: browsers normalize several of
// these in ways that make "host" differ between the parser and a reader of the
// raw string (e.g. https://budjit.example.com\@evil.com). Refuse them outright.
// eslint-disable-next-line no-control-regex
const FORBIDDEN_CHARS = /[\s\u0000-\u001f\u007f\\]/

/**
 * Validates a `return` value. Returns the normalized target, or null for
 * anything that is not exactly an https URL on an allow-listed sub-app host:
 * no userinfo, no port, no fragment, path starting with '/'.
 */
export function parseHandoffReturn(
  raw: unknown,
  targets: Map<string, string> = allowedTargets(),
): HandoffReturn | null {
  if (typeof raw !== 'string' || raw === '' || raw.length > MAX_RETURN_LENGTH) return null
  if (FORBIDDEN_CHARS.test(raw)) return null

  let url: URL
  try {
    url = new URL(raw) // no base: relative and protocol-relative ("//evil.com") values throw
  } catch {
    return null
  }
  if (url.protocol !== 'https:') return null
  if (url.username !== '' || url.password !== '') return null
  if (url.hash !== '') return null
  if (!url.pathname.startsWith('/')) return null
  // url.host includes any non-default port, so :8443 never matches.
  const audience = targets.get(url.host)
  if (!audience) return null

  return { url: url.toString(), audience }
}

/**
 * Appends the one-time code as `code=` using URLSearchParams (never string
 * concatenation), preserving every other query parameter. An existing `code`
 * parameter on the return URL is replaced, so exactly one is ever sent.
 */
export function buildHandoffRedirect(returnUrl: string, code: string): string {
  const url = new URL(returnUrl)
  url.searchParams.set('code', code)
  return url.toString()
}

// ── Surviving a social sign-in ───────────────────────────────────────────────
// Social sign-in leaves for Keycloak/the provider and comes back to
// /api/v1/auth/social/callback, which redirects to /client — the `return`
// search param is gone by then. Same trick as pendingKeyDisable.ts: keep it in
// sessionStorage (same tab) and resume once the authenticated layout mounts.

const PENDING_KEY = 'apollo_pending_handoff'
const PENDING_TTL_MS = 15 * 60 * 1000

export function rememberPendingHandoff(ret: HandoffReturn, now: number = Date.now()): void {
  try {
    sessionStorage.setItem(PENDING_KEY, JSON.stringify({ url: ret.url, at: now }))
  } catch { /* storage unavailable: the user just lands on /client */ }
}

function readPending(now: number): HandoffReturn | null {
  try {
    const raw = sessionStorage.getItem(PENDING_KEY)
    if (!raw) return null
    const parsed = JSON.parse(raw) as { url?: unknown; at?: unknown }
    if (typeof parsed.at !== 'number' || now - parsed.at > PENDING_TTL_MS || parsed.at > now + 60_000) return null
    // Re-validated: storage is script-writable, so it is never trusted as-is.
    return parseHandoffReturn(parsed.url)
  } catch {
    return null
  }
}

/** Returns the remembered return target without clearing it (retry after a failed social sign-in). */
export function peekPendingHandoff(now: number = Date.now()): HandoffReturn | null {
  return readPending(now)
}

/** Returns and clears the remembered return target. */
export function takePendingHandoff(now: number = Date.now()): HandoffReturn | null {
  const ret = readPending(now)
  clearPendingHandoff()
  return ret
}

export function clearPendingHandoff(): void {
  try { sessionStorage.removeItem(PENDING_KEY) } catch { /* ignore */ }
}

// ── Running the handoff ──────────────────────────────────────────────────────

export type HandoffResult = { ok: true } | { ok: false; message: string }

function failureMessage(err: unknown): string {
  if (err instanceof ApiError && (err.status === 400 || err.status === 403)) {
    return "Your account can't be used to sign in to that application yet. You're signed in to Apollo SFS."
  }
  return "Couldn't sign you in to that application. You're signed in to Apollo SFS — please try again from there."
}

/**
 * Gets a code from the API and sends the browser to the return URL with it.
 * On success the page is navigating away; on failure nothing has moved and the
 * caller shows `message` and falls back to /client.
 */
export async function completeHandoff(ret: HandoffReturn): Promise<HandoffResult> {
  clearPendingHandoff()
  try {
    const { code } = await createHandoff(ret.audience)
    if (typeof code !== 'string' || code === '') throw new Error('empty handoff code')
    window.location.assign(buildHandoffRedirect(ret.url, code))
    return { ok: true }
  } catch (err) {
    return { ok: false, message: failureMessage(err) }
  }
}
