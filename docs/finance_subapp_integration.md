# Integrating a Sub-Application: Finance Tracker & Goal Manager

Status: **design / integration guide** — nothing here is built yet.
Audience: whoever (human or Claude session) implements the finance app inside the Apollo SFS platform.

The finance app tracks spending and balances from the user's banks (via **Plaid**) and manages financial goals. It ships as a **website** and an **iOS app**, on the same domain, server, accounts and database cluster as Apollo SFS. This document says *where each piece plugs into the existing platform* and what must be decided before coding. Every reference to existing code was checked against the repo as of 2026-12-17 (`release-1.2.5`); items marked **VERIFY** were not confirmed and need a look first.

---

## 1. What "integrating" means here

A sub-application reuses, rather than rebuilds, these platform pieces:

| Concern | Reuse | Where it lives |
|---|---|---|
| Identity / login / social login / password reset | Keycloak realm `apollo-sfs-realm` + app-owned auth routes | `keycloak/CLAUDE.md`, `api/routes/auth/` |
| AuthN on every request | `mw.RequireAuth()` (JWT or `apollo_session` cookie, transparent refresh) | `api/routes/middleware/auth.go` |
| Per-user data isolation | Postgres RLS via `db.Queries.ForUser(userID)` | `db/CLAUDE.md` → Row-Level Security |
| Schema changes | `db/migrations/NNN_name.sql` (next free number: **069**) | `db/CLAUDE.md` → Migrations |
| Encryption at rest | Per-user AES-256-GCM key wrapped by a master key | `api/CLAUDE.md` → Encryption Model |
| Rate limiting, failure auditing, audit log | `APIRateLimit()`, `FailureAuditor`, `audit_logs` | `api/CLAUDE.md` |
| Email / notifications | `email_queue` + Postfix/SendGrid, notification bell | `api/CLAUDE.md` |
| Edge: TLS, Cloudflare, US-only GeoIP, fail2ban | host nginx | `nginx/CLAUDE.md` |
| Deploy / test / docs | `deploy.sh release`, `test-runner`, `docs/` | root `CLAUDE.md` |

What the sub-app adds: Plaid integration, finance tables, finance API routes, finance web pages, an iOS app, and background sync jobs.

---

## 2. Decisions to make first

These change the shape of the work. Recommendations are marked ✅.

| # | Decision | Options | Recommendation |
|---|---|---|---|
| D1 | **Backend placement** | (a) New `routes/finance/` package **inside the existing `api` service**; (b) separate Go service like `node-metrics-ingest` | ✅ **(a) for v1.** `RequireAuth` is coupled to the Gin session store, `SESSION_KEY`, the refresh-minting token cache and the DB `Queries`; a separate binary would have to re-wire all of it. Keep a hard package seam (no imports from finance into files/billing code) so extraction to (b) stays possible. Revisit if you want Plaid secrets out of the process that holds `KEY_ENCRYPTION_KEY` (see §6.3). |
| D2 | **URL layout** | (a) Same origin: `apollo-sfs.com/finance/*` (web) + `/api/v1/finance/*` (API); (b) subdomain `finance.apollo-sfs.com` | ✅ **(a).** The session cookie is `SameSite=Strict`, so a subdomain would not receive it unless `COOKIE_DOMAIN` is widened and CORS/CSP added. Same-origin needs no new DNS, cert (the Cloudflare origin cert may not cover it), vhost or CSP origin. |
| D3 | **Web frontend** | (a) New routes in the existing React SPA; (b) separate SPA served at `/finance/` | ✅ **(a)**, lazy-loaded. TanStack Router is file-based, so add `routes/_auth.finance.*.tsx`. Reuses `auth.tsx`, the API client (429 backoff) and Tailwind theme. Code-split so non-finance users never download Plaid/charting code. |
| D4 | **iOS app** | (a) New standalone app (own bundle ID, App Store listing); (b) a tab inside the existing React Native app | ✅ **(a)**, React Native in a new `finance-mobile/` directory copying the `mobile/` patterns (axios client, `react-native-encrypted-storage`, `react-native-app-auth`), plus Plaid's official `react-native-plaid-link-sdk`. A native SwiftUI app is also fine (Plaid LinkKit is first-party); choose by what you'd rather maintain. iOS only, per the brief — don't carry Android scaffolding. |
| D5 | **Who can use it** | all users / premium only / admin-only beta | ✅ **Admin-only beta first** (`mw.RequireAdmin()`), then premium via `mw.RequirePremium()` (402 for non-premium) once stable. Plaid charges per linked item, so an open-to-all launch has real cost. Pricing, if any, goes through the existing PayPal/product-pricing admin (`/admin/pricing`). |
| D6 | **Plaid products** | Transactions (core); Auth, Balance, Liabilities, Investments (optional) | ✅ Start with **Transactions** only (gives balances + history via `/transactions/sync`). Add Liabilities (loans/credit cards APR) and Investments later — requesting a product at Link time bills for it. |

---

## 3. Architecture

```
iOS app ──────────┐                                   ┌── Plaid API (api.plaid.com)
                  │  HTTPS                            │     ▲ link/token, exchange, sync
Browser (SPA) ────┤                                   │     │
                  ▼                                   │     │
        Cloudflare ─► host nginx (TLS, US-only GeoIP) │     │
                         │  /            → :3000 frontend (SPA incl. /finance/*)
                         │  /api/        → :8080 api  ── routes/finance/ ──┘
                         │  /api/v1/finance/webhooks/plaid  (Plaid → us, no geo gate; see §7)
                         ▼
                      api (Go/Gin) ── db-app (Postgres, RLS) ── finance_* tables
                         └── background loops (Plaid sync fallback, token health, goal reminders)
```

Plaid Link is a client-side widget: the **server** mints a short-lived `link_token`, the **client** runs Link, and the client hands back a one-time `public_token` that the **server** exchanges for a long-lived `access_token`. The access token never leaves the server.

---

## 4. Authentication & identity

Nothing new is needed; the finance routes just live under the existing `protected` group in `api/cmd/main.go`.

- **Web:** same `apollo_session` cookie as the rest of the site.
- **iOS:** same token flow as the existing mobile app (`/api/v1/mobile/auth/login|refresh|apple|google`, then `POST /mobile/auth/session` for brokered logins; tokens in the Keychain via `react-native-encrypted-storage`). **VERIFY** which Keycloak client the mobile endpoints authenticate against; if you want a separate bundle ID (D4a) decide whether to reuse `apollo-sfs-mobile` or add a public PKCE client (e.g. `apollo-finance-ios`) in the realm and export `realm.json` afterwards (see `keycloak/CLAUDE.md` → Updating the Realm Export). Reusing is simpler; a separate client gives separate revocation and audit.
- **Sign in with Apple:** an App Store app that offers Google/other social login must also offer Sign in with Apple. The existing Apple IdP uses Services ID `com.apollorowe.apollosfs.signin`; a new bundle ID needs its own Apple App ID/capability and that IdP configuration reviewed.
- **No Keycloak-rendered pages** may reach users (`keycloak/CLAUDE.md` → "No user-facing Keycloak UI"). Don't add a finance-specific Keycloak login flow.

### Two user identifiers — pick the right one

From project memory (*User identity duality*): `users.username` (PK) and the Keycloak `sub` UUID are different keys. **`files.user_id`, RLS and `ForUser()` use the `sub` UUID.** Key every finance table by `user_id uuid` (the `sub`) and use `ForUser(userID)`. Never key by username. Handler pattern: take `userID` from the gin context exactly as `routes/files.go` does.

---

## 5. Database

### 5.1 Conventions

- One migration file per change, `db/migrations/069_finance_*.sql`, **idempotent** (`IF NOT EXISTS`). Never edit an applied migration. Apply with `./db/apply-migrations.sh` (or `./deploy.sh release --migrate`).
- `apollo_api_rls` gets table privileges automatically (default privileges, migration 067) — but **RLS must be enabled and a policy written per table**, or the table is wide open to any `ForUser` transaction.
- Copy the policy shape from an existing RLS table (`files`, `recognition_groups`) — **VERIFY** the exact `USING` / `WITH CHECK` expression in `db/migrations/` and mirror it.
- Money: `BIGINT` minor units (cents) + `currency CHAR(3)`; never `float`/`numeric` surprises across Go/JS/Swift.
- Plaid's own ids (`item_id`, `account_id`, `transaction_id`) are stored for idempotent upserts but are not secrets.

### 5.2 Suggested tables

| Table | Purpose / key columns |
|---|---|
| `finance_plaid_items` | One per linked institution: `id`, `user_id`, `plaid_item_id` (unique), `institution_id`, `institution_name`, `access_token_enc` + `access_token_nonce` (**encrypted, §6.3**), `sync_cursor`, `status` (`ok`/`login_required`/`pending_expiration`/`revoked`/`error`), `last_synced_at`, `consent_expires_at` |
| `finance_accounts` | `id`, `user_id`, `item_id` FK, `plaid_account_id` (unique), `name`, `mask`, `type`/`subtype`, `current_balance`, `available_balance`, `currency`, `hidden`, `include_in_goals` |
| `finance_transactions` | `id`, `user_id`, `account_id` FK, `plaid_transaction_id` (unique), `amount`, `currency`, `posted_date`, `authorized_date`, `merchant`, `name`, `category` (Plaid) + `user_category` (override), `pending`, `notes`, `deleted_at` (soft-delete for `removed` sync events) |
| `finance_categories`, `finance_category_rules` | user-defined categories and "merchant contains X → category Y" rules |
| `finance_budgets` | per-category monthly limits |
| `finance_goals` | `id`, `user_id`, `name`, `kind` (`savings`/`debt_payoff`/`purchase`/`emergency_fund`/`custom`), `target_amount`, `target_date`, `starting_amount`, `priority`, `status`, `linked_account_id` (optional: progress = account balance), `created_at` |
| `finance_goal_contributions` | manual or auto-detected contributions: `goal_id`, `user_id`, `amount`, `occurred_on`, `source` (`manual`/`transfer_match`), `transaction_id` |
| `finance_balance_snapshots` | daily per-account balance history for net-worth and goal-projection charts |
| `finance_webhook_events` | `plaid_item_id`, `webhook_type/code`, `received_at`, `processed_at`, `error` — doubles as an idempotency/debug ledger |

### 5.3 Platform hooks you must not forget

These are the easy-to-miss places where a new user-keyed table breaks existing admin functionality:

1. **Account merge / rename.** Any table holding a user reference must be added to the lists in `api/db/user_merge.go`; `TestIntegrationUserRefsCoverSchema` fails otherwise (`docs/duplicate_accounts.md`). The merge (admin "Reconcile duplicates") **re-encrypts blobs under the surviving user's key** — so finance's encrypted Plaid tokens need a re-wrap step there too if you use the per-user key (§6.3).
2. **Username renames** need `ON UPDATE CASCADE` on any FK to `users.username` (project memory: *Username rename FK cascade*). Keying by `sub` UUID avoids this for new tables, but check the FK actually used.
3. **Account deletion** (`DELETE /admin/users/:user_id`, `routes/admin/users_delete.go`) purges files and folders but knows nothing about finance. Add a step that calls Plaid **`/item/remove`** for every item (so Plaid stops billing and the bank access is revoked) and deletes finance rows. Do the same when a premium trial expires if you gate on premium (decide: keep read-only data vs. purge — document it).
4. **User bans / suspension** (`user_bans`): decide whether sync loops skip banned users.
5. **Backups:** finance tables are in `db-app`, so they ride on the existing `pg_dump` cron — but the *encryption keys* must be backed up too, or the dump's tokens are unrecoverable (that is by design for the Plaid tokens: after a total key loss, users simply re-link).

---

## 6. Backend (Go) — `api/routes/finance/`

### 6.1 Layout

```
api/routes/finance/
  plaid_client.go     # thin wrapper over the Plaid Go SDK (or net/http); env switch sandbox/production
  links.go            # POST /finance/plaid/link-token, POST /finance/plaid/exchange, update-mode token
  items.go            # list/remove items, reconnect
  sync.go             # /transactions/sync cursor loop → upsert/soft-delete
  webhook.go          # Plaid webhook receiver + JWT verification
  accounts.go  transactions.go  categories.go  budgets.go
  goals.go            # CRUD, contributions, projection endpoint
  insights.go         # spending by category/month, net worth, cash-flow
api/routes/services/finance_*.go   # business logic (follow the existing handlers→services split)
api/models/finance_*.go
```

Register in `cmd/main.go` inside `protected` (see §2 D5 for the gate):

```go
financeGroup := protected.Group("/finance")      // + mw.RequireAdmin() or mw.RequirePremium()
{
    financeGroup.POST("/plaid/link-token", fh.CreateLinkToken)
    financeGroup.POST("/plaid/exchange",   fh.ExchangePublicToken)
    financeGroup.GET ("/accounts",         fh.ListAccounts)
    financeGroup.GET ("/transactions",     fh.ListTransactions)   // cursor/offset + filters
    financeGroup.GET ("/goals",            fh.ListGoals)
    // ...
}
// Webhook is OUTSIDE `protected`: Plaid has no session. See §7.
v1.POST("/finance/webhooks/plaid", fh.PlaidWebhook)
```

### 6.2 Plaid flow

1. `POST /finance/plaid/link-token` → server calls `/link/token/create` with `client_user_id = userID` (the `sub`, never email), `products`, `country_codes: ["US"]`, `webhook: https://apollo-sfs.com/api/v1/finance/webhooks/plaid`, and for iOS an `redirect_uri` (universal link, §8.3). Returns only `link_token`.
2. Client opens Link; on success sends `public_token` + selected institution to `POST /finance/plaid/exchange`.
3. Server calls `/item/public_token/exchange`, **encrypts** the `access_token`, stores the item, fetches `/accounts/get`, kicks off the first `/transactions/sync`.
4. Ongoing: Plaid sends `SYNC_UPDATES_AVAILABLE`; the webhook handler enqueues a sync for that item. Sync loops `/transactions/sync` with the stored `cursor` until `has_more=false`, applying `added`/`modified`/`removed` **in one DB transaction together with the cursor update** (so a crash replays safely — upserts keyed on `plaid_transaction_id`).
5. Reconnect: on `ITEM_LOGIN_REQUIRED` / `PENDING_EXPIRATION` / `PENDING_DISCONNECT`, set `status`, surface it in the notification bell, and offer **update mode** (a link token created with the item's `access_token` instead of `products`).
6. `USER_PERMISSION_REVOKED` / user removes the item → `/item/remove`, mark revoked, keep or delete history per §5.3.3 policy.

Add a **fallback loop** (started next to the other loops in `cmd/main.go`, same style as `PremiumExpiryLoop`/`NotificationLoop`): sync every item not synced in N hours, snapshot balances daily, and send goal reminders. Use the existing "claim with `FOR UPDATE SKIP LOCKED`" pattern from the recognition queue if you add a job table, so multiple replicas never double-sync.

### 6.3 Protecting Plaid access tokens (highest-risk secret in this feature)

An `access_token` lets whoever holds it read a user's bank data for as long as the item lives. Treat it above file keys.

- **Never** log it, return it from any endpoint, put it in audit `details`, or include it in error messages (note `FailureAuditor` records "the internal cause for 5xx" — make sure Plaid errors are scrubbed first).
- **Encrypt at rest** with AES-256-GCM, random nonce per token, stored in `access_token_enc`/`access_token_nonce`. Key choice:
  - *Simple (v1):* reuse the per-user key pattern (`users.encrypted_key`). Cost: the account-merge re-encryption path must handle it (§5.3.1).
  - *Better:* a dedicated `FINANCE_TOKEN_KEY` env var (32 bytes base64, like `KEY_ENCRYPTION_KEY`) so compromising/rotating the file-encryption master key neither exposes nor invalidates Plaid tokens. Add a `key_version` column so rotation is possible.
- Decrypt only inside the sync/webhook service, only for the duration of a Plaid call.
- Because `apollo_api` has `BYPASSRLS` on the bare pool, workers (sync loop, webhook) see every user's rows: filter by `user_id`/`item_id` explicitly in SQL there (`db/CLAUDE.md`), and use `ForUser(item.UserID)` for any write that should be user-scoped.

### 6.4 Goals engine

Keep it plain and server-side so web and iOS agree:

- **Progress** = linked-account balance (or `starting_amount` + sum of contributions).
- **Projection:** monthly required = `(target − progress) / months_left`; compare to trailing 3-month average net contribution → on-track / behind / ahead and projected completion date.
- **Debt payoff** goals: use Liabilities data when enabled, else user-entered balance/APR; support avalanche vs snowball ordering.
- Expose a single `GET /finance/goals/:id/projection` rather than duplicating the math in TypeScript and Swift.

### 6.5 Config & env

Add to `cmd/config.go` (read via the existing config loader), `docker-stack.yml` (`api` service `environment:`), and `scripts/deploy/env.catalog` (that's how `deploy.sh deploy` prompts for `.env` values — **VERIFY** the catalog format there):

| Variable | Purpose |
|---|---|
| `PLAID_CLIENT_ID`, `PLAID_SECRET` | Credentials for the **active** environment |
| `PLAID_ENV` | `sandbox` \| `production` (separate secrets per env; start in sandbox) |
| `PLAID_WEBHOOK_URL` | Public webhook URL sent in `link/token/create` |
| `PLAID_REDIRECT_URI` | Universal-link URI for OAuth institutions (must also be registered in Plaid's dashboard) |
| `FINANCE_TOKEN_KEY` | Access-token encryption key (§6.3) |
| `FINANCE_ENABLED` | Feature flag; empty = routes not registered, loops not started (mirrors the `RECOGNITION_URL` empty-disables pattern) |

Never commit these; `.env` is gitignored.

---

## 7. Edge: nginx, fail2ban, CSP

All in `nginx/conf.d/apollo-sfs.conf` (deploy with `sudo cp nginx/conf.d/* /etc/nginx/conf.d/ && sudo nginx -t && sudo systemctl reload nginx`).

1. **SPA and API paths need no new `location`** — `/` and `/api/` already proxy to the frontend and API.
2. **Plaid webhook and the US-only GeoIP gate.** Every app `location` has `if ($geo_block) { return 444; }`. Plaid's webhook sources are Plaid's own IPs; whether they geolocate to the US is not something to bet on. Add a dedicated `location = /api/v1/finance/webhooks/plaid` **without** the geo gate (copying the `/api/` proxy block) and rely on cryptographic verification (below) instead of IP. Optionally also restrict by Plaid's published webhook IP list. Plaid's published list changes — **VERIFY** current list in Plaid docs before hard-coding anything.
3. **Webhook authentication** (mandatory, in `webhook.go`): verify the `Plaid-Verification` JWT header — ES256, fetch the key by `kid` from `/webhook_verification_key/get` (cache it), reject if `iat` is older than 5 minutes, and compare the JWT's `request_body_sha256` to the SHA-256 of the raw body (read the raw bytes *before* JSON-parsing). Respond 200 quickly and do the sync asynchronously.
4. **Rate limit / fail2ban:** the webhook route must not be subject to the per-IP `APIRateLimit` (it's outside `protected`, good) but give it its own generous limiter and body-size cap. Check `fail2ban/filter.d/nginx-api-scan.conf` — it bans IPs probing **404** API paths; a mis-pathed webhook from Plaid would get Plaid's IP banned, so test the exact path in sandbox before going live.
5. **CSP.** The `Content-Security-Policy` header is set in nginx (and **VERIFY** whether the frontend container's `frontend/nginx.conf` also sets one — both must be updated or the stricter wins). Plaid Link on web needs (confirm exact hosts in Plaid's CSP docs at implementation time): `script-src https://cdn.plaid.com`, `frame-src https://cdn.plaid.com`, `connect-src` for Plaid's Link/telemetry origins. Add them only to what's needed; don't loosen `default-src`.
6. **Universal Links for iOS OAuth** — see §8.3: extend `nginx/well-known/.well-known/apple-app-site-association` and copy it with the separate `cp -r nginx/well-known/.well-known /etc/nginx/well-known/` step (it is **not** covered by the `conf.d` deploy).
7. **Upload/timeout settings** on `/api/` (500 MB bodies, 3600 s timeouts) are file-oriented but harmless for finance.

---

## 8. Clients

### 8.1 Web (`frontend/`)

- Routes under `frontend/src/routes/_auth.finance*.tsx` (inherits the `_auth` protected layout). Suggested pages: Overview (net worth, cash flow), Accounts, Transactions (search/filter/recategorize), Budgets, Goals (list + detail with projection chart), Settings (linked institutions, reconnect, remove).
- Plaid Link: `react-plaid-link` (or the script from `cdn.plaid.com`). Flow: fetch `link_token` → `usePlaidLink` → `onSuccess(public_token)` → `POST /finance/plaid/exchange`. Handle `onExit` errors and the OAuth return page (`/finance/plaid-oauth`) which re-opens Link with `receivedRedirectUri`.
- Data fetching with TanStack Query. Per project memory (*Frontend test query-mock pattern*): page tests must **key-branch the `useQuery` mock** when a page issues several array queries, or they'll cross-contaminate.
- Charts: use the repo's existing approach (**VERIFY** whether a chart lib is already a dependency before adding one). Currency formatting via `Intl.NumberFormat`, amounts from the API as integer cents.
- Add privacy/terms updates (`routes/privacy.tsx`, `terms.tsx`) — see §10.

### 8.2 iOS (`finance-mobile/`)

- Copy `mobile/`'s structure: `src/api` (axios + refresh interceptor), `src/context` auth, Keychain token storage. Same `API_BASE_URL`.
- Link: `react-native-plaid-link-sdk` (RN) or LinkKit (Swift). Same server flow as web.
- **Do not** store bank data in plaintext on device. If you cache for offline, use the encrypted store (SQLCipher or Keychain-wrapped key), and clear it on sign-out. Default to online-only for v1.
- Biometric/passcode app lock (LocalAuthentication) is expected for a banking-adjacent app.
- Push: reuse the existing notification pipeline (APNs key in the API config per `mobile/CLAUDE.md`) for "reconnect your bank", "goal off track", "goal reached".
- Release: its own bundle ID, App Store Connect record, and TestFlight; document in a new `docs/finance_app_setup.md` (mirror `docs/mobile_app_setup.md`).

### 8.3 OAuth institutions on iOS

Many banks use OAuth redirects. iOS requires a **universal link** `redirect_uri` (not a custom scheme): register `https://apollo-sfs.com/finance/plaid-oauth` in Plaid's dashboard, add the path to `apple-app-site-association` for the finance app's `appID`, enable Associated Domains (`applinks:apollo-sfs.com`) in the app, and pass the same URI as `PLAID_REDIRECT_URI`. nginx serves the AASA file directly (see §7.6).

---

## 9. Deployment, testing, docs

- **Images/services:** if you stay in-process (D1a) there is **no new Swarm service** — only an `api` and `frontend` rebuild (`./deploy.sh release --services api,frontend`). If you choose D1b, copy the `node-metrics-ingest` pattern: `api/cmd/finance/`, `api/Dockerfile.finance`, a `docker-stack.yml` service pinned to `node.labels.apollo-manager == true`, and add it to the service list in `deploy.sh` (**VERIFY** how `release` enumerates services).
- **Migrations first:** `./deploy.sh release --migrate --services api,frontend` so tables exist before the new API boots.
- **Env:** add the new variables to `.env` on the manager, `docker-stack.yml`, and `scripts/deploy/env.catalog`.
- **Rollout:** sandbox → Plaid production approval (requires Plaid's application/security review and per-product enablement; allow lead time) → admin-only → premium/all.
- **Tests:** Go unit tests for sync apply logic (added/modified/removed, replay idempotency), webhook JWT verification, goal projection math; an RLS integration test proving user A cannot read user B's finance rows (model on `api/db/rls_integration_test.go`); Jest page tests; a Playwright happy-path in **Plaid sandbox** (`user_good`/`pass_good`, institution "First Platypus Bank"). The `test-runner` picks up Go/Jest/Playwright automatically if tests live in the existing suites — the Playwright leg runs against the live `frontend` container, so keep sandbox-only credentials in the test environment and never in the repo.
- **Docs:** update root `CLAUDE.md` (Key Documentation list, env-var table with a `PLAID_*` row), `api/CLAUDE.md` (a "Finance" section like the Recognition one), `db/CLAUDE.md` (table list), `frontend/CLAUDE.md`, and add `docs/plaid_setup.md` (dashboard setup, webhook URL, redirect URI, env switching).

---

## 10. Security, privacy & compliance checklist

- [ ] Plaid access tokens encrypted at rest, never logged/returned (§6.3).
- [ ] RLS on every finance table + an integration test that proves isolation.
- [ ] Webhook JWT + body-hash verification; replay window enforced (§7.3).
- [ ] Plaid error payloads scrubbed before logging/auditing.
- [ ] `/item/remove` on user-initiated unlink, account deletion, ban-and-purge, and premium lapse (if purging).
- [ ] User-facing **data deletion** control (unlink + "delete my finance data") and export.
- [ ] Privacy policy & terms updated: Plaid's role, categories of data collected, retention, how to revoke. Plaid also requires its end-user privacy policy link to be presented at Link time (configured in the Plaid dashboard).
- [ ] Production Plaid access requires completing Plaid's application / security questionnaire; read current requirements at implementation time.
- [ ] Financial amounts and merchant names are **sensitive PII**: keep them out of `audit_logs.details`, URLs, analytics and email bodies (use "a transaction posted", not the merchant/amount).
- [ ] Rate-limit link-token creation per user (Plaid bills per item, and a loop here is expensive).
- [ ] Admin pages must show **counts/health only** (items linked, items in error), never users' balances or transactions.
- [ ] Not financial advice: add a disclaimer on goal projections.

---

## 11. Suggested build order

1. **Foundations:** decisions D1–D6; Plaid sandbox account; migration 069 (items, accounts, transactions) with RLS + RLS test; env/config plumbing behind `FINANCE_ENABLED`.
2. **Link & sync:** link-token + exchange + encrypted token storage; `/transactions/sync` engine; webhook receiver + verification; nginx location; admin-only gate.
3. **Web read-only:** Accounts and Transactions pages; reconnect (update mode) flow.
4. **Goals & budgets:** migration for goals/contributions/budgets/snapshots; projection endpoint; web Goals + Overview.
5. **Platform hooks:** account merge, deletion, ban handling, audit entries, notification-bell items (§5.3).
6. **iOS app:** auth, Link (with universal-link OAuth), accounts/transactions/goals, push, app lock; TestFlight.
7. **Hardening & launch:** privacy/terms, Plaid production approval, load/rate-limit review, widen from admin → premium (or all).

---

## 12. Open questions for you

1. Admin-only → premium → everyone, or a separate paid add-on? (affects §5.3, billing integration)
2. New App Store app vs. a tab in the existing mobile app (D4)?
3. Reuse the `apollo-sfs-mobile` Keycloak client or create a finance-specific one (§4)?
4. On account deletion / premium lapse: purge finance history or retain read-only?
5. Which Plaid products beyond Transactions (Liabilities, Investments, Balance)?
6. Do you want shared/household goals (two users, one goal)? It changes the ownership model (RLS keyed to one `user_id` no longer fits) — better to decide before the schema is cut.
