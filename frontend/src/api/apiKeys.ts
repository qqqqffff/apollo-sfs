import { get, post, patch, put, del } from './client'
import type {
  APIKey, APIKeyScope, APIKeyUsage, APIKeyUsageWindow, IssuedAPIKey, RotatedAPIKey,
} from '../types/api'

export interface CreateAPIKeyInput {
  name: string
  scopes: APIKeyScope[]
  // "Rotates in N days from today"; 0 = never. Max 365.
  rotation_days: number
  rate_limit_per_min?: number
  notify_on_rotation: boolean
  weekly_usage_email: boolean
  rate_limit_alert: boolean
}

export type UpdateAPIKeyInput = CreateAPIKeyInput

// listAPIKeys returns the current user's keys. Passing `path` populates
// matching_operations per key — used by the share-directory modal so the
// list can show which keys cover the folder being shared.
export function listAPIKeys(path?: string): Promise<{ items: APIKey[] }> {
  const qs = path ? `?path=${encodeURIComponent(path)}` : ''
  return get<{ items: APIKey[] }>('/me/api-keys' + qs)
}

export function createAPIKey(input: CreateAPIKeyInput): Promise<IssuedAPIKey> {
  return post<IssuedAPIKey>('/me/api-keys', input)
}

// updateAPIKey fully replaces an existing key's settings. The secret never
// changes here (see rotateAPIKey). rotation_days only moves the rotation date
// when it differs from the key's current interval.
export function updateAPIKey(id: string, input: UpdateAPIKeyInput): Promise<APIKey> {
  return patch<APIKey>('/me/api-keys/' + id, input)
}

export function revokeAPIKey(id: string): Promise<void> {
  return del<void>('/me/api-keys/' + id)
}

// rotateAPIKey mints a new secret (returned once). The previous secret keeps
// working for the user's grace window, or stops at once if the key is paused.
export function rotateAPIKey(id: string): Promise<RotatedAPIKey> {
  return post<RotatedAPIKey>(`/me/api-keys/${id}/rotate`, {})
}

// setAPIKeyDisabled pauses (true) or resumes (false) a key.
export function setAPIKeyDisabled(id: string, disabled: boolean): Promise<APIKey> {
  return put<APIKey>(`/me/api-keys/${id}/disabled`, { disabled })
}

export function getAPIKeyUsage(id: string, window: APIKeyUsageWindow): Promise<APIKeyUsage> {
  return get<APIKeyUsage>(`/me/api-keys/${id}/usage?window=${window}`)
}
