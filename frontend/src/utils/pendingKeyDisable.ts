// The rotation email's "Disable this API key" button links to
// /settings/api-keys?disable=<id>. A signed-out user is bounced to /login,
// which always lands on the home page afterwards, so remember the request
// here (sessionStorage survives the Keycloak/social redirect in the same tab)
// and resume it once the authenticated layout mounts.

const STORAGE_KEY = 'apollo_pending_api_key_disable'

// rememberPendingKeyDisable records the key id when the blocked location is
// the API keys page with ?disable=.
export function rememberPendingKeyDisable(location: { pathname?: string; search?: unknown } | undefined): void {
  if (!location || location.pathname !== '/settings/api-keys') return
  const search = location.search as Record<string, unknown> | undefined
  const id = search && typeof search.disable === 'string' ? search.disable : null
  if (!id) return
  try { sessionStorage.setItem(STORAGE_KEY, id) } catch { /* storage unavailable */ }
}

// takePendingKeyDisable returns and clears a remembered key id.
export function takePendingKeyDisable(): string | null {
  try {
    const id = sessionStorage.getItem(STORAGE_KEY)
    if (id) sessionStorage.removeItem(STORAGE_KEY)
    return id
  } catch {
    return null
  }
}
