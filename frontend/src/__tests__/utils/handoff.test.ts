const mockCreateHandoff = jest.fn()
jest.mock('../../api/auth', () => ({ createHandoff: (...a: unknown[]) => mockCreateHandoff(...a) }))

import { ApiError } from '../../api/client'
import {
  buildHandoffRedirect,
  clearPendingHandoff,
  completeHandoff,
  parseHandoffReturn,
  peekPendingHandoff,
  rememberPendingHandoff,
  takePendingHandoff,
} from '../../utils/handoff'

const OK = 'https://budjit.apollo-sfs.com/auth/callback'

describe('parseHandoffReturn allow-list', () => {
  test.each([
    ['plain callback', OK],
    ['root path', 'https://budjit.apollo-sfs.com/'],
    ['no explicit path (normalizes to /)', 'https://budjit.apollo-sfs.com'],
    ['existing query string', 'https://budjit.apollo-sfs.com/cb?next=%2Fgoals&x=1'],
    ['upper-case host (parser lower-cases it)', 'https://BUDJIT.apollo-sfs.com/cb'],
    ['explicit default port', 'https://budjit.apollo-sfs.com:443/cb'],
  ])('accepts %s', (_name, value) => {
    const r = parseHandoffReturn(value)
    expect(r).not.toBeNull()
    expect(new URL(r!.url).host).toBe('budjit.apollo-sfs.com')
    expect(r!.audience).toBe('budjit')
  })

  test.each([
    ['suffix look-alike', 'https://budjit.apollo-sfs.com.evil.com/cb'],
    ['prefix look-alike', 'https://evilbudjit.apollo-sfs.com/cb'],
    ['apex host', 'https://apollo-sfs.com/cb'],
    ['other subdomain', 'https://www.apollo-sfs.com/cb'],
    ['nested subdomain', 'https://x.budjit.apollo-sfs.com/cb'],
    ['http', 'http://budjit.apollo-sfs.com/cb'],
    ['protocol-relative', '//evil.com/cb'],
    ['protocol-relative to allowed host', '//budjit.apollo-sfs.com/cb'],
    ['javascript:', 'javascript:alert(1)'],
    ['data:', 'data:text/html,<script>alert(1)</script>'],
    ['relative path', '/client'],
    ['bare host', 'budjit.apollo-sfs.com/cb'],
    ['userinfo before allowed host', 'https://evil.com@budjit.apollo-sfs.com/cb'],
    ['allowed host as userinfo', 'https://budjit.apollo-sfs.com@evil.com/cb'],
    ['userinfo with password', 'https://user:pw@budjit.apollo-sfs.com/cb'],
    ['backslash trick', 'https://budjit.apollo-sfs.com\\@evil.com/cb'],
    ['backslash path', 'https://evil.com\\.budjit.apollo-sfs.com/cb'],
    ['non-default port', 'https://budjit.apollo-sfs.com:8443/cb'],
    ['fragment', 'https://budjit.apollo-sfs.com/cb#frag'],
    ['leading space', ' https://budjit.apollo-sfs.com/cb'],
    ['embedded tab', 'https://budjit.apollo-sfs.com/c\tb'],
    ['embedded newline', 'https://budjit.apollo-sfs.com/cb\n'],
    ['null byte', 'https://budjit.apollo-sfs.com/\u0000'],
    ['unicode dot homograph', 'https://budjit。apollo-sfs.com.evil.com/cb'],
    ['too long', 'https://budjit.apollo-sfs.com/' + 'a'.repeat(3000)],
    ['empty string', ''],
  ])('rejects %s', (_name, value) => {
    expect(parseHandoffReturn(value)).toBeNull()
  })

  test.each([undefined, null, 42, {}, ['https://budjit.apollo-sfs.com/cb']])('rejects non-string %p', (value) => {
    expect(parseHandoffReturn(value)).toBeNull()
  })
})

describe('buildHandoffRedirect', () => {
  test('appends code and preserves the existing query', () => {
    const out = new URL(buildHandoffRedirect('https://budjit.apollo-sfs.com/cb?next=%2Fgoals&x=1', 'abc'))
    expect(out.origin).toBe('https://budjit.apollo-sfs.com')
    expect(out.pathname).toBe('/cb')
    expect(out.searchParams.get('next')).toBe('/goals')
    expect(out.searchParams.get('x')).toBe('1')
    expect(out.searchParams.get('code')).toBe('abc')
  })

  test('encodes the code rather than concatenating it', () => {
    const out = buildHandoffRedirect(OK, 'a&b=c#d')
    expect(new URL(out).searchParams.getAll('code')).toEqual(['a&b=c#d'])
    expect(new URL(out).searchParams.has('b')).toBe(false)
  })

  test('replaces a pre-existing code param so exactly one is sent', () => {
    const out = new URL(buildHandoffRedirect(OK + '?code=attacker', 'real'))
    expect(out.searchParams.getAll('code')).toEqual(['real'])
  })
})

describe('pending handoff (survives the social sign-in round trip)', () => {
  beforeEach(() => sessionStorage.clear())

  test('round-trips a valid target and clears it on take', () => {
    rememberPendingHandoff(parseHandoffReturn(OK)!)
    expect(peekPendingHandoff()?.url).toBe(OK)
    expect(peekPendingHandoff()).not.toBeNull() // peek does not clear
    expect(takePendingHandoff()?.url).toBe(OK)
    expect(takePendingHandoff()).toBeNull()
  })

  test('is re-validated on read: tampered storage is ignored', () => {
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: 'https://evil.com/cb', at: Date.now() }))
    expect(takePendingHandoff()).toBeNull()
    sessionStorage.setItem('apollo_pending_handoff', JSON.stringify({ url: 'https://budjit.apollo-sfs.com.evil.com/', at: Date.now() }))
    expect(peekPendingHandoff()).toBeNull()
    sessionStorage.setItem('apollo_pending_handoff', 'not json')
    expect(peekPendingHandoff()).toBeNull()
  })

  test('expires after 15 minutes', () => {
    const t0 = 1_000_000
    rememberPendingHandoff(parseHandoffReturn(OK)!, t0)
    expect(peekPendingHandoff(t0 + 14 * 60_000)).not.toBeNull()
    expect(peekPendingHandoff(t0 + 16 * 60_000)).toBeNull()
  })

  test('clearPendingHandoff removes it', () => {
    rememberPendingHandoff(parseHandoffReturn(OK)!)
    clearPendingHandoff()
    expect(peekPendingHandoff()).toBeNull()
  })
})

describe('completeHandoff', () => {
  const assign = jest.fn()
  const realLocation = window.location

  beforeEach(() => {
    sessionStorage.clear()
    mockCreateHandoff.mockReset()
    assign.mockReset()
    Object.defineProperty(window, 'location', { configurable: true, value: { assign } })
  })
  afterAll(() => Object.defineProperty(window, 'location', { configurable: true, value: realLocation }))

  test('requests a code for the audience and navigates to the return URL with it', async () => {
    mockCreateHandoff.mockResolvedValue({ code: 'one-time' })
    const res = await completeHandoff(parseHandoffReturn(OK + '?next=%2Fgoals')!)
    expect(res).toEqual({ ok: true })
    expect(mockCreateHandoff).toHaveBeenCalledWith('budjit')
    const target = new URL(assign.mock.calls[0][0])
    expect(target.origin + target.pathname).toBe(OK)
    expect(target.searchParams.get('next')).toBe('/goals')
    expect(target.searchParams.get('code')).toBe('one-time')
  })

  test('reports a clear message and does not navigate when the API refuses', async () => {
    mockCreateHandoff.mockRejectedValue(new ApiError(403, 'forbidden'))
    const res = await completeHandoff(parseHandoffReturn(OK)!)
    expect(res.ok).toBe(false)
    expect(res.ok === false && res.message).toMatch(/signed in to Apollo SFS/)
    expect(assign).not.toHaveBeenCalled()
  })

  test('treats a network failure or an empty code as a failure', async () => {
    mockCreateHandoff.mockRejectedValueOnce(new Error('network'))
    expect((await completeHandoff(parseHandoffReturn(OK)!)).ok).toBe(false)
    mockCreateHandoff.mockResolvedValueOnce({ code: '' })
    expect((await completeHandoff(parseHandoffReturn(OK)!)).ok).toBe(false)
    expect(assign).not.toHaveBeenCalled()
  })

  test('clears the remembered target so a retry cannot loop', async () => {
    rememberPendingHandoff(parseHandoffReturn(OK)!)
    mockCreateHandoff.mockResolvedValue({ code: 'c' })
    await completeHandoff(parseHandoffReturn(OK)!)
    expect(peekPendingHandoff()).toBeNull()
  })
})
