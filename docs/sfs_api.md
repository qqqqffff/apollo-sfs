# SFS S3-like API

The SFS API gives premium subscribers programmatic, S3-style access to their existing apollo-sfs storage allocation. It uses the same encrypted MinIO backing, the same per-user drive routing, and the same row-level security as the web UI — the API is a different lens onto identical data.

Everything described here lives under `/api/v1/sfs/`. All endpoints are POST except `GET /api/v1/sfs/api-key/info`; all request and response bodies are JSON.

---

## Authentication

Every request must carry an API key in the `Authorization` header:

```
Authorization: Bearer sfs_<prefix>_<secret>
```

Keys are issued from `https://files.example.com/settings/api-keys` and the secret is shown exactly once (and once more at every rotation). Lost the secret? Rotate the key from the website to get a new one — the database only stores the argon2id hash.

A key can be **paused** (from the website or `POST /api-key/disable`); a paused key gets `403 api key is disabled` on every bucket endpoint.

### Rotation, grace windows, and `X-API-Key-Warning`

Rotating a key (from the website or `POST /api/v1/sfs/api-key/rotate`) mints a new prefix and secret on the same key — same id, scopes, settings, and metrics. The previous secret keeps working for the owner's **grace window**: 14 days by default, adjustable from immediately (0) to 30 days on the Profile page. Rotating a paused key from the website retires its old secret immediately.

Each key also has a **rotation interval** ("rotates in N days", 0 = never, max 365). Past its rotation date the current secret keeps working for the grace window, then is rejected with `401` until the key is rotated (from the website — an API rotate needs a secret that still works).

Every response to a request made with a secret on borrowed time — a rotated-out secret, or a current one past its rotation date — carries:

```
X-API-Key-Warning: API Key used expires in hh:mm:ss.
```

Hours are not wrapped at 24 (a fresh 14-day window reads `336:00:00`). Treat the header as a signal to switch to the new secret.

Free-tier accounts can call the management endpoints to list zero keys but cannot issue them; SFS requests with no key, an unknown key, or a key whose owner is non-premium all return `401`.

---

## Scopes

Each key carries one or more `(operation, path_prefix)` scope rules. The operation is one of:

- `read` — covers `/get` and `/head` (and `/list` against the same prefix).
- `write` — covers `/put`.
- `delete` — covers `/delete` and the source half of `/move`.
- `list` — covers `/list` (a `read` scope on the same prefix also satisfies `list`).

The `path_prefix` is matched on directory boundaries: a scope on `photos/` covers `photos/cat.jpg` but not `photographer/headshot.jpg`. An empty prefix covers the whole bucket. A scope on `photos` (no trailing slash) covers exactly the object `photos` and anything under `photos/`.

A scope can optionally be **pinned to a storage node and speed** (set through `POST /api-key/info`, below). New folders created by a `/put` or `/move` through that scope, and uploads to the bucket root, land on the pinned drive. Folders that already exist keep their own drive — a pin can't move them; migrate the folder from the website instead. Subfolders the API creates always inherit their parent's drive.

A scope mismatch returns `403 scope_required` with the operation and key in the response body so the client can present a useful error.

---

## Buckets

The `:bucket_id` path parameter must equal the API key's owning username (the Keycloak subject UUID) or the literal alias `me`. Any other value returns `403`.

---

## Common metadata shape

Every endpoint that returns object metadata uses the same shape:

```json
{
  "key": "photos/2024/cat.jpg",
  "parent": "be8da95e-…",
  "created_at": "2025-05-21T14:02:11Z",
  "updated_at": "2025-05-21T14:02:11Z",
  "remaining_quota": 42949672960,
  "size": 184320,
  "content_type": "image/jpeg",
  "extension": "jpg"
}
```

- `parent` is the folder UUID or the literal string `"root"`.
- Times are UTC ISO-8601.
- `remaining_quota` is `storage_quota_bytes - storage_used_bytes`, never negative.

---

## Endpoints

### `POST /api/v1/sfs/buckets/me/put`

Returns a presigned URL the client uses to upload the actual bytes. The file does not yet exist in MinIO when this responds; the upload completes when the client POSTs the bytes to `upload_url`.

Request:
```json
{
  "key": "photos/2024/cat.jpg",
  "content_type": "image/jpeg",
  "size_bytes": 184320
}
```

Response:
```json
{
  "upload_url": "/api/v1/files/upload/p?token=…&name=cat.jpg",
  "expires_at": "2025-05-21T14:17:11Z",
  "metadata": { /* see above; size and content_type reflect the request */ }
}
```

To actually upload, the client POSTs a multipart form (`file=<bytes>`) to `upload_url` within `expires_at`.

Scope needed: `write` on `key`.

### `POST /api/v1/sfs/buckets/me/get`

Returns a presigned download URL for the existing object.

Request: `{ "key": "photos/2024/cat.jpg" }`

Response:
```json
{
  "download_url": "/api/v1/files/<file_id>/download/p?token=…",
  "expires_at": "2025-05-21T14:17:11Z",
  "metadata": { /* full metadata of the object */ }
}
```

Scope needed: `read` on `key`.

### `POST /api/v1/sfs/buckets/me/head`

Returns just the metadata — no presign. Useful for existence / mtime checks.

Request: `{ "key": "photos/2024/cat.jpg" }`

Response: `{ "metadata": { /* full metadata */ } }`

Scope needed: `read` on `key`.

### `POST /api/v1/sfs/buckets/me/delete`

Removes the object. Quota is reclaimed.

Request: `{ "key": "photos/2024/cat.jpg" }`

Response: `{ "metadata": { /* snapshot of the deleted object */ } }`

Scope needed: `delete` on `key`.

### `POST /api/v1/sfs/buckets/me/list`

Lists files under a prefix. Subfolders are not enumerated — list each level separately if you need a recursive walk.

Request:
```json
{
  "prefix": "photos/2024",
  "limit": 50,
  "continuation_token": null
}
```

Response:
```json
{
  "objects": [
    { /* metadata for each object */ }
  ],
  "next_continuation_token": "eyJvIjoxMDB9"
}
```

`limit` defaults to `50` and is capped at `200`. Pass `next_continuation_token` back in to fetch the next page; an empty/absent value means the list is exhausted.

Scope needed: `list` (or `read`) on `prefix`.

### `POST /api/v1/sfs/buckets/me/move`

Renames and / or moves an object. Both the source delete and the destination write are scope-checked. If the destination path involves new folders, they are auto-created inside the same transaction so a quota failure rolls them back.

Request:
```json
{ "key": "drafts/notes.md", "new_key": "archive/2024/notes.md" }
```

Response: `{ "metadata": { /* metadata reflecting the new path */ } }`

Scopes needed: `delete` on `key` **and** `write` on `new_key`.

---

## Key management

These endpoints act on the key in the `Authorization` header itself — no website session needed. They share the per-IP and per-key rate limits above and count toward the key's metrics. Changing the key requires its **current** secret: a rotated-out secret in its grace window gets `403` here (it may only `GET /api-key/info`).

### `POST /api/v1/sfs/api-key/rotate`

Rotates the key. No request body.

```json
{
  "raw_key": "sfs_Q2xb3k8yZ0A_....",
  "key": { "id": "4f1c…", "name": "backup", "key_prefix": "Q2xb3k8yZ0A", "rotated_at": "2026-12-01T15:04:05Z", "next_rotation_at": "2027-03-01T15:04:05Z", "…": "…" },
  "previous_key": {
    "key_prefix": "Fk2mA9q1pXc",
    "valid_until": "2026-12-15T15:04:05Z",
    "grace_days": 14,
    "grace_seconds": 1209600
  }
}
```

`raw_key` is shown only in this response. `previous_key.valid_until` equals `key.rotated_at` (and `grace_seconds` is `0`) when the owner's grace window is 0. If the owner turned on rotation emails, they get one with a one-click link to disable the key. A paused key can't be rotated through the API (`403`).

### `POST /api/v1/sfs/api-key/disable` · `POST /api/v1/sfs/api-key/enable`

Pause or resume the key. No request body. Both are idempotent.

```json
{ "id": "4f1c…", "enabled": false, "disabled_at": "2026-12-01T15:04:05Z", "disabled_via": "api" }
```

A paused key still authenticates on these two routes (and `GET /api-key/info`) so it can be resumed — **unless it was paused from the website** (`disabled_via: "web"`, e.g. via the rotation email's "Disable this API key" button). That pause is the owner's "this wasn't me" switch, so `/enable` refuses it with `403`; only the website can resume it.

### `GET /api/v1/sfs/api-key/info`

```json
{
  "id": "4f1c…",
  "name": "backup",
  "key_prefix": "Q2xb3k8yZ0A",
  "secret_status": "current",
  "enabled": true,
  "disabled_via": null,
  "scopes": [
    {
      "path_prefix": "photos",
      "operations": ["list", "read", "write"],
      "storage_node": { "id": "9b0e…", "name": "pi5" },
      "speed": "fast",
      "pinned": true
    }
  ],
  "rate_limit_per_min": 300,
  "rate_limit_bounds": { "min": 1, "max": 1000 },
  "rotation_days": 90,
  "rotation_bounds": { "min": 0, "max": 365 },
  "last_rotated_at": "2026-12-01T15:04:05Z",
  "next_rotation_at": "2027-03-01T15:04:05Z",
  "notifications": { "rotation": true, "weekly_usage": false, "rate_limit_alert": false },
  "created_at": "2026-06-01T12:00:00Z",
  "last_used_at": "2026-12-01T15:03:59Z"
}
```

Scopes are grouped per path. `storage_node`/`speed` is where that path's new files land: the pinned drive when `pinned` is true, otherwise the folder's own drive (or the primary drive if the folder doesn't exist yet). `secret_status` is `"retired"` when called with a rotated-out secret.

### `POST /api/v1/sfs/api-key/info`

Partially updates the key; send only the fields to change. Returns the updated info (same shape as `GET`), so a `GET` body can be edited and posted straight back.

| Field | Rules |
| ----- | ----- |
| `name` | Non-empty. |
| `scopes` | Replaces **all** scopes. Each: `path_prefix`, `operations` (any of `read`, `write`, `delete`, `list`), optional `storage_node` (server id or name, or the `{id, name}` object from `GET`) and `speed` (`"fast"` or `"standard"`). Give either or both to pin a drive; `"pinned": false` (or neither) leaves the scope unpinned. |
| `rate_limit_per_min` | Within `rate_limit_bounds` (1–1000). |
| `rotation_days` | Within `rotation_bounds` (0 = never, max 365). A new value counts from today; the same value keeps the current schedule. |
| `notifications` | Any of `rotation`, `weekly_usage`, `rate_limit_alert` (booleans). |
| `id`, `key_prefix`, `last_rotated_at` | Read-only. Sending a different value is a `400`. |

Storage pinning is checked against the owner's allocations: a node/speed the owner has no drive on is `403`; a node/speed matching more than one of their drives is `400` (give both); a `path_prefix` that already exists on a different drive is `409`.

---

## Error codes

| Status | When                                                                          |
| ------ | ----------------------------------------------------------------------------- |
| `200`  | Success. (`/put` returns the same 200 — the URL is the work product.)        |
| `400`  | Malformed key (leading `/`, `..`, control characters, > 32 deep, etc.)        |
| `401`  | Missing / unknown / revoked / expired key, a rotated-out secret past its grace window, a key past its rotation date + grace window, or key's owner does not exist. |
| `402`  | Key valid but the owning user is not premium and not admin.                   |
| `403`  | `bucket_id` mismatch, scope rule does not cover the requested operation, key is paused, or a key-management change made with a rotated-out secret. |
| `409`  | `POST /api-key/info`: a pinned scope's path already lives on a different drive. |
| `404`  | Object not found in the resolved path.                                        |
| `413`  | `size_bytes` would exceed quota.                                              |
| `500`  | Internal error (database, MinIO, presign service).                            |
| `503`  | API key service not configured (server-side; only seen during initial setup). |

The `403 scope_required` response includes additional fields so clients can show a useful message:

```json
{
  "error": "scope_required",
  "operation": "write",
  "object_key": "photos/2024/cat.jpg",
  "detail": "api key does not grant \"write\" on \"photos/2024/cat.jpg\""
}
```

---

## Rate limiting

SFS endpoints inherit the standard per-IP rate limit applied to every public route, and are additionally capped per key. Every key carries its own `rate_limit_per_min` (requests/minute), settable when the key is created or edited, up to a global ceiling of **1000/min**. The default for new keys is 300/min. Exceeding it returns `429` with the key's current limit in the body:

```json
{ "error": "api key rate limit exceeded", "limit": 300 }
```

Throttled requests show up in the key's metrics, and the owner can opt in (per key) to an email when a key hits its limit — at most one per key per hour.

Issue separate keys per consumer if you want independent rate budgets for different scripts or apps sharing an account.

---

## End-to-end example

A complete write → list → read → delete cycle using `curl`:

```bash
KEY="sfs_xxx_yyyyy"      # the raw key the UI showed you once
HOST="https://files.example.com"

# 1. Reserve an upload slot + get a presign.
read -r UPLOAD_URL <<< "$(curl -sX POST $HOST/api/v1/sfs/buckets/me/put \
  -H "Authorization: Bearer $KEY" \
  -d '{"key":"sample/hello.txt","content_type":"text/plain","size_bytes":12}' \
  | jq -r .upload_url)"

# 2. Send the bytes.
echo -n "hello world!" > /tmp/hello.txt
curl -sX POST "$HOST$UPLOAD_URL" -F "file=@/tmp/hello.txt"

# 3. List the folder we just wrote into.
curl -sX POST $HOST/api/v1/sfs/buckets/me/list \
  -H "Authorization: Bearer $KEY" \
  -d '{"prefix":"sample"}'

# 4. Pull it back down.
DL_URL=$(curl -sX POST $HOST/api/v1/sfs/buckets/me/get \
  -H "Authorization: Bearer $KEY" \
  -d '{"key":"sample/hello.txt"}' | jq -r .download_url)
curl -s "$HOST$DL_URL"

# 5. Clean up.
curl -sX POST $HOST/api/v1/sfs/buckets/me/delete \
  -H "Authorization: Bearer $KEY" \
  -d '{"key":"sample/hello.txt"}'
```

The same flow works against the sandbox PayPal-driven dev environment as long as your key was issued to a user who has at least one drive allocated and is in the `premium` group (or is an admin).
