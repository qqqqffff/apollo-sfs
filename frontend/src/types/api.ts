export interface User {
  username: string
  email: string
  storage_used_bytes: number
  storage_quota_bytes: number
  last_seen_at: string | null
  created_at: string
  is_admin: boolean
  is_premium: boolean
  premium_granted_at: string | null
  // Admin-granted Premium "trial" expiry (independent of real PayPal
  // billing) — null means either not premium, or premium granted with no
  // expiry (permanent). Set via the admin Users page's role editor.
  premium_expires_at?: string | null
  // True when the admin has restricted this account from purchasing a new
  // Premium subscription (set on a Premium → User demotion).
  premium_purchase_blocked?: boolean
  // True when the user has an active/suspended premium subscription of their
  // own — distinct from is_premium, which is also true for every admin
  // regardless of whether they ever subscribed. Lets the UI show a separate
  // Premium badge alongside Admin only when an admin actually subscribed, and
  // gates the real upgrade flow's visibility.
  premium_subscribed: boolean
  // Present only when premium_subscribed is true.
  premium_environment?: 'sandbox' | 'live'
  premium_plan?: 'monthly' | 'annual'
  premium_current_period_end?: string | null
  active_ban?: UserBan | null
  linked_providers: string[]
  // Admin's session-scoped sandbox-payments toggle (resets on logout/session
  // expiry — never persisted). Always false for non-admins.
  sandbox_payments_enabled: boolean
  // Admin's session-scoped storage-expansion-override toggle (resets on
  // logout/session expiry — never persisted). Always false for non-admins.
  // When true, the Add Storage modal always routes purchases through the
  // capacity expansion request flow instead of a direct buy.
  expansion_override_enabled: boolean
  // Gates the profile-page feedback form — disabled by default; admins grant
  // it per-user from the admin Feedback → Access tab.
  feedback_access_enabled: boolean
}

export type APIKeyOperation = 'read' | 'write' | 'delete' | 'list'

export interface APIKeyScope {
  id?: string
  operation: APIKeyOperation
  path_prefix: string
  // Storage node + speed (drive) this scope's new folders and root-level
  // uploads land on. null = the folder's own drive, else the primary drive.
  drive_id?: string | null
}

export interface APIKey {
  id: string
  username: string
  name: string
  key_prefix: string
  // Requests/minute this key is allowed to make against the SFS API.
  rate_limit_per_min: number
  created_at: string
  last_used_at: string | null
  // Legacy hard expiry from before rotation existed; never set on new keys.
  expires_at: string | null
  revoked_at: string | null
  // "Rotates in N days" (0 = never). The current secret is due for rotation
  // at next_rotation_at; past it, it keeps working for the owner's grace
  // window (Profile → API key rotation), then stops until rotated.
  rotation_interval_days: number
  rotated_at: string
  next_rotation_at: string | null
  // Paused keys reject every request. disabled_via 'web' = paused from this
  // site, which only this site can undo.
  disabled_at: string | null
  disabled_via: 'web' | 'api' | null
  notify_on_rotation: boolean
  weekly_usage_email: boolean
  rate_limit_alert: boolean
  scopes?: APIKeyScope[]
  matching_operations?: APIKeyOperation[]
}

// Global ceiling no key's rate limit may exceed — mirrors
// services.MaxRateLimitPerMin on the backend.
export const API_KEY_MAX_RATE_LIMIT_PER_MIN = 1000
export const API_KEY_DEFAULT_RATE_LIMIT_PER_MIN = 300

// Longest rotation interval (1 year) — mirrors services.MaxRotationIntervalDays.
// 0 means the key never rotates.
export const API_KEY_MAX_ROTATION_DAYS = 365
// Recommended cadence; keys older than these since their last rotation are
// flagged yellow / red on the API keys page.
export const API_KEY_ROTATION_WARN_DAYS = 90
export const API_KEY_ROTATION_CRITICAL_DAYS = 180
// Rotation intervals over this (or 0 = never) count as long-lived.
export const API_KEY_LONG_LIVED_DAYS = 180
// Grace window bounds for a rotated-out secret (user preference).
export const API_KEY_MAX_GRACE_DAYS = 30
export const API_KEY_DEFAULT_GRACE_DAYS = 14

export interface IssuedAPIKey {
  raw_key: string
  key: APIKey
}

// RotatedAPIKey is the rotate endpoints' response: the new secret (shown once)
// and the window the previous secret keeps working for.
export interface RotatedAPIKey extends IssuedAPIKey {
  previous_key: {
    key_prefix: string
    valid_until: string
    grace_days: number
    grace_seconds: number
  }
}

export type APIKeyUsageWindow = '15m' | '30m' | '1h' | '12h' | '24h' | '48h'

export interface APIKeyUsagePoint {
  t: string
  reads: number
  writes: number
  deletes: number
  throttled: number
}

export interface APIKeyUsage {
  window: APIKeyUsageWindow
  step_seconds: number
  points: APIKeyUsagePoint[]
}

export interface File {
  id: string
  user_id: string
  folder_id: string | null
  name: string
  mime_type: string
  size_bytes: number
  // Capture date from media metadata (EXIF/container); null when unavailable.
  taken_at: string | null
  // Hidden files are excluded from collection views unless explicitly shown.
  hidden: boolean
  created_at: string
  updated_at: string
  // Only present on the single-file GET endpoint; undefined in list responses.
  has_low_variant?: boolean
  // Upload origin: "web" | "device" | "google_drive" | "google_photos" |
  // "email_backup_gmail" | "email_backup_microsoft" | "file_server".
  source: string
  // Set when uploaded/synced from a registered mobile device; resolve against
  // listDevices() to show a device name. Undefined for web/import uploads.
  device_id?: string
}

// Device mirrors a row in the `devices` table (mobile device registrations).
export interface Device {
  id: string
  user_id: string
  name: string
  platform: 'ios' | 'android'
  created_at: string
  last_seen_at: string
}

// MathGameScore mirrors a row in the backend `math_game_scores` table: one
// completed game of the /math-game mental-math test for the signed-in user.
export interface MathGameScore {
  id: string
  username: string
  score: number
  total: number
  duration_ms: number
  created_at: string
}

export type FolderKind = 'regular' | 'media' | 'email'

export interface Folder {
  id: string
  user_id: string
  parent_id: string | null
  name: string
  kind: FolderKind
  // Recursive sum of all file sizes under this folder. Populated by listing
  // endpoints; 0 on bare single-folder responses (create/rename/move).
  size_bytes: number
  // Optional pin to a specific drive for this folder's direct uploads. Null
  // means dynamic primary-first/least-full routing (today's default behavior).
  drive_id: string | null
  // Premium AI face/pet/object indexing toggle. Only meaningful for media
  // collections.
  ai_recognition_enabled: boolean
  created_at: string
  updated_at: string
}

export type FolderDriveMigrationStatus = 'pending' | 'in_progress' | 'completed' | 'failed'

// FolderDriveMigration tracks a single job moving a folder's whole subtree
// (its files plus every descendant folder's files) from one drive to another
// server & tier, and reparenting the folder under dest_parent_id on arrival.
export interface FolderDriveMigration {
  id: string
  folder_id: string
  // Destination folder the folder is reparented under on the target drive.
  // Null = the destination drive's root (folder becomes top-level there).
  dest_parent_id: string | null
  status: FolderDriveMigrationStatus
  total_files: number
  files_moved: number
  total_bytes: number
  bytes_moved: number
  error_message: string | null
  created_at: string
  completed_at: string | null
}

// DriveMigrationEligibility bundles the most recent migration for a folder
// with rate-limit bookkeeping (3 changes per folder per rolling 30 days).
export interface DriveMigrationEligibility {
  migration: FolderDriveMigration | null
  recent_count: number
  limit: number
  window_days: number
  next_eligible_at: string | null
}

export interface UserPreferences {
  user_id: string
  media_autoupload_folder_id: string | null
  // Show the "+" add-storage buttons on the client home page and upload modal.
  show_storage_buttons: boolean
  // Auto-open the storage upgrade modal when an upload would push usage past
  // 75% of quota or exceed it.
  storage_prompt_enabled: boolean
  // Warn in the notification bell when the most recent Google or email backup
  // is more than 30 days old. Premium-only; default false.
  backup_stale_notify: boolean
  // Drive (server & tier) the file browser lands on for a multi-drive user.
  // Null = no default (falls back to the primary drive / drive picker). A
  // display preference, distinct from the upload-routing primary drive.
  default_drive_id: string | null
  // Hide the drive-speed-benchmark promo card in the Add Storage modal.
  // Default false.
  hide_benchmark_promo: boolean
  // Whether the base / premium onboarding spotlight tours have already been
  // shown to this account. Each auto-plays exactly once — on first login, and
  // on the first login where premium is active. Stored on the account rather
  // than in localStorage so a new browser or cleared site data doesn't replay
  // them. Both default false.
  onboarding_base_seen: boolean
  // How long a rotated-out API key secret (or one past its rotation date)
  // keeps working: 0 (immediately) to 30 days. Default 14.
  api_key_grace_days: number
  onboarding_premium_seen: boolean
  created_at: string
  updated_at: string
}

export type MediaSort = 'taken_at' | 'created_at' | 'name' | 'source'
export type HiddenMode = 'hide' | 'show' | 'only'

// MediaType buckets a file by its mime_type prefix, matching the backend's
// db.MediaType* constants.
export type MediaType = 'image' | 'video' | 'other'

// UploadSource is the closed set of values the backend writes to files.source.
export const UPLOAD_SOURCES = [
  'web',
  'device',
  'google_drive',
  'google_photos',
  'email_backup_gmail',
  'email_backup_microsoft',
  'file_server',
] as const
export type UploadSource = (typeof UPLOAD_SOURCES)[number]

// MediaFilters narrows a media collection listing. Dates are `YYYY-MM-DD`
// (what <input type="date"> produces); empty strings/arrays mean "no filter".
export interface MediaFilters {
  takenAfter: string
  takenBefore: string
  uploadedAfter: string
  uploadedBefore: string
  sources: string[]
  mediaTypes: MediaType[]
  // Recognition group ids — the labeled people/pets/objects filter.
  groupIds: string[]
}

export const EMPTY_MEDIA_FILTERS: MediaFilters = {
  takenAfter: '',
  takenBefore: '',
  uploadedAfter: '',
  uploadedBefore: '',
  sources: [],
  mediaTypes: [],
  groupIds: [],
}

// countMediaFilters returns how many of the filter's facets are active — the
// number shown on the toolbar's Filter badge.
export function countMediaFilters(f: MediaFilters): number {
  return (
    (f.takenAfter ? 1 : 0) +
    (f.takenBefore ? 1 : 0) +
    (f.uploadedAfter ? 1 : 0) +
    (f.uploadedBefore ? 1 : 0) +
    (f.sources.length > 0 ? 1 : 0) +
    (f.mediaTypes.length > 0 ? 1 : 0) +
    (f.groupIds.length > 0 ? 1 : 0)
  )
}

export interface FolderContents {
  folder: Folder | null
  subfolders: PageResult<Folder>
  files: PageResult<File>
}

export interface PageResult<T> {
  items: T[]
  next_token: string
}

// ── AI recognition (premium) ────────────────────────────────────────────────

export type RecognitionKind = 'face' | 'pet' | 'object'

export interface RecognitionJobCounts {
  pending: number
  processing: number
  done: number
  failed: number
  skipped: number
}

export interface RecognitionGroupCounts {
  face: number
  pet: number
  object: number
}

export interface RecognitionStatus {
  enabled: boolean
  service_available: boolean
  counts: RecognitionJobCounts
  groups: RecognitionGroupCounts
  // Encrypted crop bytes this collection's indexing stores against the
  // user's quota (shown as the storage note in the groups modal).
  storage_bytes: number
}

export interface RecognitionGroup {
  id: string
  user_id: string
  collection_id: string
  kind: RecognitionKind
  class_label?: string
  auto_label: string
  user_label?: string
  member_count: number
  cover_detection_id?: string
  file_count: number
  cover_file_id?: string
  created_at: string
  updated_at: string
}

export interface RecognitionGroupSearchHit {
  id: string
  collection_id: string
  collection_name: string
  kind: RecognitionKind
  class_label?: string
  label: string
  file_count: number
  cover_detection_id?: string
  cover_file_id?: string
}

// SearchResults is the /search payload: the classic folders+files lists plus
// labeled recognition groups for premium users (key absent otherwise).
export interface SearchResults extends FolderContents {
  recognition_groups?: PageResult<RecognitionGroupSearchHit>
}

export interface Invitation {
  id: string
  invited_by_user_id: string
  email: string
  token_expires_at: string
  accepted_at: string | null
  revoked_at: string | null
  created_at: string
  initial_quota_bytes: number
  grant_admin: boolean
  grant_premium: boolean
  // Optional Premium trial expiry applied at registration time — meaningful
  // only alongside grant_premium (and ignored when grant_admin is also set).
  // Null/absent means a permanent grant.
  premium_expires_at?: string | null
  invitation_url?: string
}

// Share mirrors the backend ShareInfo: a grant giving one recipient (matched
// by account email) access to a single file or a folder subtree.
export interface Share {
  id: string
  owner_user_id: string
  recipient_email: string
  file_id: string | null
  folder_id: string | null
  // Files: recipient may download (viewing is always allowed).
  // Folders: recipient may download contained files.
  can_download: boolean
  // Folders only: recipient may upload into the folder.
  can_upload: boolean
  // Folders only: the share covers all descendant folders.
  include_children: boolean
  revoked_at: string | null
  created_at: string
  item_type: 'file' | 'folder'
  item_name: string
  item_size_bytes: number
  item_mime_type?: string
  // Present on recipient-facing listings.
  owner_email?: string
  share_url: string
}

export interface UploadResponse {
  id: string
  name: string
  mime_type: string
  size_bytes: number
  folder_id: string
  // Drive the file was routed to, so a bulk uploader can credit the right
  // drive's quota bar as each file lands.
  drive_id: string | null
}

export interface FavoriteList {
  files: File[]
  folders: Folder[]
}

export interface InterestSubmission {
  id: string
  name: string
  email: string
  desired_storage_gb: number
  use_case: string
  ip_address: string
  created_at: string
  provisioned_at: string | null
  invitation_id: string | null
}

export interface InterestFormSettings {
  daily_cap: number
  updated_at: string
}

export interface BannedIP {
  id: number
  ip: string
  jail: string
  banned_at: string
  unbanned_at: string | null
  ban_count: number
  country: string
  city: string
}

export interface QuotaAllocationSnapshot {
  drive_id: string
  server_name: string
  drive_type: 'nvme' | 'hdd'
  quota_bytes: number
}

// StorageAllocationChangeDetails is the structured before/after breakdown for
// a "storage_allocations_updated" audit entry / quota_changed notification —
// rendered behind a "Breakdown" expand button by AllocationChangeBreakdown.
export interface StorageAllocationChangeDetails {
  reason?: string
  before: QuotaAllocationSnapshot[]
  after: QuotaAllocationSnapshot[]
}

// OperationAuditDetails rides on file/folder operation entries (uploads,
// renames, moves, deletes): how long the server took and, for uploads, how
// fast the bytes arrived. Mirrors models.OperationAuditDetails.
export interface OperationAuditDetails {
  duration_ms: number
  size_bytes?: number
  transfer_ms?: number
  avg_speed_bps?: number
  chunks?: number
  previous_name?: string
  destination?: string
}

// RequestFailureDetails rides on *_failed / request_failed entries — a request
// by this user that ended in a 4xx/5xx. Mirrors models.RequestFailureDetails.
export interface RequestFailureDetails {
  status: number
  method: string
  route: string
  error?: string
  cause?: string
  duration_ms: number
  repeats?: number
}

// PremiumAuditDetails rides on premium.granted/revoked/expired entries.
export interface PremiumAuditDetails {
  source: 'subscription' | 'self_billed' | 'admin_trial'
  status?: string
  reason?: string
  plan?: string
  period_end?: string
}

export interface AccountMergeDetails {
  merged_accounts: DuplicateAccount[]
  previous_username?: string
  username: string
  email: string
  quota_bytes: number
}

export type AuditDetails =
  | StorageAllocationChangeDetails
  | OperationAuditDetails
  | RequestFailureDetails
  | PremiumAuditDetails
  | AccountMergeDetails

export interface AuditLog {
  id: string
  target_username: string
  actor_username: string
  action: string
  resource_type: string | null
  resource_id: string | null
  resource_name: string | null
  details?: AuditDetails
  created_at: string
}

// ── Duplicate accounts (admin reconcile) ───────────────────────────────────

export interface DuplicateAccount {
  username: string
  email: string
  is_admin: boolean
  is_premium: boolean
  premium_expires_at?: string
  storage_quota_bytes: number
  storage_used_bytes: number
  allocations: number
  created_at: string
  last_seen_at?: string
  keep: boolean
}

export interface DuplicateGroup {
  action: 'merge' | 'normalize'
  accounts: DuplicateAccount[]
  username: string
  email: string
  quota_bytes: number
  keycloak_id?: string
  blocker?: string
}

export interface RekeyResult {
  checked: number
  current: number
  rekeyed: number
  rekey_bytes: number
  missing: number
  unreadable?: string[]
}

export interface DuplicateOutcome extends DuplicateGroup {
  status: 'merged' | 'normalized' | 'skipped' | 'failed'
  error?: string
  rekey?: RekeyResult
}

export interface DuplicateReconcileRun {
  running: boolean
  started_by: string
  started_at: string
  finished_at?: string
  outcomes: DuplicateOutcome[]
  indexes_created: boolean
  error?: string
}

export interface DuplicateAccountsResponse {
  groups: DuplicateGroup[]
  run: DuplicateReconcileRun | null
}

export type BanType = 'banned' | 'suspended'

export interface UserBan {
  id: number
  username: string
  ban_type: BanType
  violation_code: string
  comments: string
  banned_by: string
  banned_at: string
  expires_at: string | null
  pardoned_at: string | null
  pardoned_by: string | null
}

export interface AccountRestriction {
  error: 'banned' | 'suspended'
  violation_code: string
  comments: string
  banned_at: string
  expires_at?: string | null
}

export type ExpansionRequestStatus =
  | 'opened' | 'invoice_sent' | 'accepted' | 'approved' | 'expanded'
  | 'completed' | 'expired' | 'refunded' | 'rejected'

export interface ServerExpansionRequest {
  id: string
  username: string
  server_id: string
  plan_id: string
  storage_type: 'nvme' | 'hdd'
  bytes_requested: number
  deposit_amount_cents: number
  full_price_cents: number
  currency: string
  payment_method: string
  paypal_order_id: string
  paypal_capture_id: string | null
  status: ExpansionRequestStatus
  is_custom: boolean
  pre_quota_bytes: number
  post_quota_bytes: number | null
  expires_at: string
  approval_due_at: string | null
  approved_at: string | null
  expansion_due_at: string | null
  created_at: string
  completed_at: string | null
  refund_id: string | null
  cancellation_reason: string | null
  payment_due_at: string | null
  reminder_sent_at: string | null
  server_name: string
  server_state: string
  user_email: string
  // Latest invoice summary (custom requests, admin listing only).
  invoice_number?: string
  invoice_status?: string
  invoice_sent_at?: string
  invoice_accept_due_at?: string
}

export type FeedbackCategory = 'bug' | 'feature' | 'general'
export type FeedbackStatus = 'new' | 'reviewed' | 'archived'

export interface Feedback {
  id: string
  user_id: string
  username: string
  category: FeedbackCategory
  message: string
  status: FeedbackStatus
  created_at: string
  updated_at: string
}

export const FEEDBACK_CATEGORIES: Record<FeedbackCategory, string> = {
  bug:     'Bug report',
  feature: 'Feature request',
  general: 'General feedback',
}

export const VIOLATION_CODES: Record<string, string> = {
  illegal_activity:    'Illegal or fraudulent activity (§4)',
  third_party_rights:  'Violation of third-party rights (§4)',
  violence_harm:       'Violence and serious harm (§4)',
  child_exploitation:  'Child exploitation (§4)',
  system_attacks:      'System attacks (§4)',
  spam:                'Unsolicited bulk communications (§4)',
  reverse_engineering: 'Reverse engineering or circumvention (§4)',
  unauthorized_resale: 'Unauthorized resale or redistribution (§4)',
  security_risk:       'Security risk to service or users (§6)',
  material_breach:     'Material breach of agreement (§6)',
  other:               'Other / unspecified reason',
}
