# Application Design Guidelines

Standards that keep Apollo SFS and its sub-applications (Budj.It first) looking and behaving like one product. They are **descriptive of the existing web app first** — the values below are what `frontend/` already uses (Tailwind CSS 4 defaults, no custom theme in `index.css`) — so a sub-app that follows them matches without any shared package. Where a rule is a new decision rather than an observed convention, it is marked *(new)*.

Applies to: web (React + Tailwind) and iOS (native or React Native). iOS mappings are in §9.

## 1. Principles

1. **One product, many apps.** A user moving from Apollo SFS to Budj.It should not notice a seam: same navbar, same colors, same type, same controls.
2. **Plain and calm.** White surfaces on a light-gray page, one blue accent, minimal shadow. No gradients or decorative illustration in app chrome.
3. **Sensitive data is quiet.** Money and files are private: no loud colors for neutral data, no sensitive values in titles, URLs or notifications.
4. **Each app owns its content, not its chrome.** Navbar, auth screens, profile and error pages are shared patterns (§6); only the page body is app-specific.

## 2. Design tokens

Tailwind default palette. Use these class names (web) or the hex values (iOS / charts).

### Color

| Role | Tailwind | Hex | Use |
|---|---|---|---|
| Page background | `bg-gray-50` | `#F9FAFB` | `<body>` / app shell |
| Surface | `bg-white` | `#FFFFFF` | cards, navbar, modals, dropdowns |
| Border | `border-gray-200` | `#E5E7EB` | card/navbar/input borders; `divide-gray-100` between rows |
| Text primary | `text-gray-900` | `#111827` | headings, key values |
| Text body | `text-gray-700` / `-600` | `#374151` / `#4B5563` | body, nav links |
| Text secondary | `text-gray-500` | `#6B7280` | helper text, labels |
| Text muted | `text-gray-400` | `#9CA3AF` | placeholders, section eyebrows (not for essential info — fails contrast on white) |
| **Accent / primary** | `bg-blue-600`, hover `bg-blue-700` | `#2563EB` / `#1D4ED8` | primary buttons, links, active nav (`text-blue-600 bg-blue-50`) |
| Success | `green-600` on `green-50` | `#16A34A` | positive state, goal reached, income |
| Warning | `amber-600` on `amber-50` | `#D97706` | attention, approaching limit, impersonation |
| Danger | `red-600` on `red-50` | `#DC2626` | destructive actions, errors, over-budget |

Rules:
- **Blue is the only brand accent in every app.** Sub-apps must not introduce their own brand color for buttons, links or nav. App identity comes from the name and icon (§6.2), not a different palette.
- Semantic colors carry meaning only: green = good, amber = caution, red = bad/destructive. Don't use red/green for decoration, and never *only* color — pair with an icon or sign (`+`/`−`) for accessibility.
- *(new)* **Finance values:** show money in `text-gray-900`; color only deltas and status (e.g. "over budget" red). Negative amounts use a leading `−` and aren't red by default; red is reserved for "needs attention".
- Chart categorical colors: start from `#2563EB` (blue-600), then `#0891B2` (cyan-600), `#7C3AED` (violet-600), `#D97706` (amber-600), `#DB2777` (pink-600), `#64748B` (slate-500). Keep ≥ 3:1 against white, label directly or via legend, never rely on hue alone.
- **Dark mode: not supported today** — don't add it to one app alone. If added, it's a platform-wide change to these tokens.

### Typography

System font stack (Tailwind default `font-sans`) — **no web fonts** (also keeps CSP and load time simple). iOS: SF (system font), Dynamic Type enabled.

| Role | Classes | Notes |
|---|---|---|
| Brand wordmark (navbar) | `text-sm font-semibold tracking-tight text-gray-900` | |
| Page title | `text-xl sm:text-2xl font-bold text-gray-900` | one per page |
| Section title | `text-base font-semibold text-gray-900` | |
| Body | `text-sm text-gray-700` | default size is **small**; this is a dense, utility UI |
| Helper / caption | `text-xs text-gray-500` | |
| Eyebrow / group label | `text-xs font-semibold text-gray-400 uppercase tracking-wider` | menu section headers |
| Big number (stat) | `text-2xl font-bold text-gray-900 leading-none` | |

Numbers in tables/amount columns: `tabular-nums`, right-aligned.

### Spacing, shape, elevation

- Page container: `max-w-6xl mx-auto px-4 sm:px-6 py-6 sm:py-8`.
- Navbar: height `h-14`, `px-4 sm:px-6`, `bg-white border-b border-gray-200`, sticky `z-50`.
- **Radius:** cards/modals `rounded-xl`; buttons, inputs, dropdowns `rounded-lg`; nav links/small chips `rounded-md`; pills/avatars/badges `rounded-full`.
- **Elevation:** flat by default (border, no shadow). `shadow-lg` only for floating layers (dropdowns, popovers); `shadow-sm` allowed on a primary call-to-action. Modals: `shadow-xl` over a `bg-black/40` scrim *(new — match existing modals if they differ)*.
- Spacing scale: 4-px steps (`gap-1/2/3/4`, `p-4/5/6`). Card padding `px-5 py-4`.
- Icons: `react-icons/md` (Material), sized by text (`text-base`/`text-xl`). iOS: SF Symbols with the closest meaning.

## 3. Components

Copy these class recipes so sub-apps are pixel-compatible. If you extract them into a shared package later, these are the specs.

**Card** — `bg-white border border-gray-200 rounded-xl px-5 py-4`; list-style card: `rounded-xl divide-y divide-gray-100` with rows `px-5 py-3`.

**Primary button** — `px-4 py-2 text-sm font-medium bg-blue-600 hover:bg-blue-700 text-white rounded-lg transition-colors cursor-pointer disabled:opacity-50`.
**Secondary** — `… bg-white border border-gray-300 text-gray-700 hover:bg-gray-50 rounded-lg`.
**Destructive** — primary shape in `bg-red-600 hover:bg-red-700`; always behind a confirm modal (§5).
**Link-button / tertiary** — `text-sm text-blue-600 hover:text-blue-700`.
One primary button per view region.

**Input** — `w-full px-3 py-2 text-sm border border-gray-300 rounded-lg focus:outline-none focus:ring-2 focus:ring-blue-500`; label above in `text-sm font-medium text-gray-700`; error `text-xs text-red-600` under the field with `border-red-500`.

**Badge / chip** — `rounded-full text-xs font-medium px-2.5 py-1`, neutral `bg-gray-100 text-gray-700`; semantic variants use `-50` background + `-700` text.

**Dropdown / popover** — `absolute … mt-1 bg-white border border-gray-200 rounded-lg shadow-lg py-1 z-50`; items `px-4 py-2 text-sm text-gray-600 hover:text-gray-900 hover:bg-gray-50`; active item `text-blue-600 bg-blue-50 font-medium`. Closes on outside click and `Esc`. Reference implementation: `frontend/src/components/AppsMenu.tsx`.

**Tables** — header `text-xs font-semibold text-gray-500 uppercase`, rows separated by `divide-y divide-gray-100`, hover `hover:bg-gray-50`, no zebra striping.

**Empty state** — centered `text-sm text-gray-500` message + one primary action. **Loading** — skeleton blocks in `bg-gray-100 animate-pulse` matching the final layout (no layout shift); spinners only for button-level pending (`disabled:opacity-50`).

**Toasts / notices** — use the shared `NotificationContext` (`notify`) on web; inline banners `rounded-lg border px-4 py-3 text-sm` in the semantic `-50` / `-700` pair for page-level states.

## 4. Layout & navigation

- **Every app's web shell has the same navbar** (§6.1): brand on the left, app-specific links next to it, then notification bell → **Apps menu** → profile chip → sign out on the right; the hamburger below `xl` (1280 px).
- Active nav link: `text-blue-600 bg-blue-50 font-medium`; inactive `text-gray-600 hover:text-gray-900 hover:bg-gray-100`.
- Mobile web: single column, navbar collapses to the hamburger panel; tap targets ≥ 40 px.
- Max content width 72 rem (`max-w-6xl`); dense data (tables, charts) may use full container width but never wider.
- iOS: tab bar (≤ 5 tabs) for top-level sections, large-title navigation bars, system back-swipe preserved.

## 5. Interaction & content patterns

- **Confirm destructive actions** in a modal that names the object ("Unlink *Chase*? Transactions are kept / deleted"). Pardon/ban-style `confirm()` is legacy; use the modal components.
- **Optimistic UI** only for reversible, low-risk toggles; money-moving or data-deleting actions wait for the server.
- **Errors:** say what happened and what to do, no stack traces or provider internals; retry on 429 with backoff (the shared API client already does).
- **Voice:** sentence case, no exclamation marks, second person ("Your goal is on track"). Currency formatted with `Intl.NumberFormat` (`en-US`, `USD`), dates `MMM d, yyyy`; relative time only for < 7 days.
- **Accessibility (required):** WCAG AA contrast, visible focus ring (`focus:ring-2 focus:ring-blue-500`), every icon-only button has `aria-label`, menus use `role="menu"/"menuitem"` + `aria-expanded`, charts have a text/table alternative, respect `prefers-reduced-motion`. iOS: VoiceOver labels, Dynamic Type, Reduce Motion.
- **Motion:** 150 ms `transition-colors` / chevron rotate; nothing longer than 200 ms in chrome.

## 6. Cross-application standards

### 6.1 Navbar contract

Left → right: brand (icon 26 px + wordmark), app links, spacer, **notification bell** (if the app has notifications), **Apps menu** (`MdApps` icon button, 32 px, opens the application switcher), **profile chip** (`MdPerson` + username + badges, links to the account page), **Sign out** (≥ `xl`), hamburger (< `xl`).

The Apps menu is the **only** way apps link to each other. It lists every application (including the current one, so users can always return to Apollo SFS). Source of truth today: `frontend/src/config/apps.ts` (`SUB_APPS`). A sub-app must render the same list with **Apollo SFS first** and mark itself current (`text-blue-600 bg-blue-50`, `aria-current="page"`, no external-link icon). Keep the list in sync — until it's shared, copy the file or serve it from `GET /api/v1/apps` *(new, recommended once there's a second sub-app)*.

### 6.2 Brand & naming

- Apollo SFS keeps its existing icon (`AppIcon`). Each sub-app gets **its own 144×144-viewBox SVG icon** in the same flat, single-shape style, used in the navbar, favicon, and iOS app icon, plus a wordmark in the same type style. *Name rendering:* "Budj.It" in UI text; `budjit` in code, hostnames, bundle IDs.
- Tab titles: `<Page> · <App>` (e.g. `Goals · Budj.It`); favicon per app.

### 6.3 Sessions and sign-in

- One Keycloak realm and one account, **one login screen**: Apollo SFS's. A sub-app with no session redirects to `https://apollo-sfs.com/login?return=<its callback URL>`; Apollo signs the user in (or skips the form if they already are) and sends the browser back with a one-time `?code=`, which the sub-app's backend redeems for an identity and turns into its own session. Sub-apps never render a sign-in form and never show a Keycloak page (see `keycloak/CLAUDE.md` → "No user-facing Keycloak UI"). Contract and rules: `docs/auth_handoff.md`.
- Sign-out in one app should offer "Sign out everywhere" (Keycloak end-session); plain sign-out only ends that app's session.
- Account settings (password, linked accounts, username) live **only** in Apollo SFS (`/client/profile`); a sub-app's profile chip links there.
- Suspended/banned users see the same suspended screen text in every app.

### 6.4 Shared UX vocabulary

Use the same words everywhere: **Sign in / Sign out** (not Log in), **Account**, **Premium**, **Settings**, **Delete**, **Remove** (unlinks, not destructive of source data), **Notifications**.

## 7. Web implementation checklist for a new sub-app

- [ ] Tailwind 4 with the default theme (no custom palette); same `bg-gray-50` shell.
- [ ] Navbar per §6.1 including Apps menu with Apollo SFS first.
- [ ] Components use §3 recipes; one primary button per region.
- [ ] Favicon, `<title>` format, theme-color `#2563EB`.
- [ ] CSP/headers at least as strict as Apollo SFS's (`nginx/conf.d/apollo-sfs.conf`); add only the third-party hosts the app needs.
- [ ] Skeleton loading, empty states, error banners follow §3 / §5.
- [ ] Axe (or equivalent) pass with no serious violations; keyboard-only walkthrough of the main flow.
- [ ] Cross-link back to Apollo SFS via Apps menu; account links to `https://apollo-sfs.com/client/profile`.

## 8. Extending the shared system

- **Add or change a token** → update this doc *and* `frontend/` in the same change; announce in each sub-app's changelog.
- **Add a sub-app to the switcher** → append to `SUB_APPS` in `frontend/src/config/apps.ts` (the navbar and mobile menu pick it up automatically) and to each sub-app's copy.
- **Longer term:** when a second sub-app exists, extract tokens + the §3 components into a small versioned package (`@apollo/ui`) or at least a shared Tailwind preset, and replace the copied class recipes with it. Until then, this document is the contract.

## 9. iOS mapping

| Web | iOS |
|---|---|
| `bg-gray-50` page | `systemGroupedBackground`-like `#F9FAFB` (light) |
| `blue-600` accent | `Color(#2563EB)` as `AccentColor` in the asset catalog |
| `rounded-xl` card | 12 pt continuous corner radius, 1 pt `#E5E7EB` stroke, no shadow |
| `rounded-lg` button | 10 pt radius, 44 pt min height |
| `text-sm` body | `.subheadline` (15 pt) with Dynamic Type; titles `.title2` bold |
| Apps menu | toolbar button (SF Symbol `square.grid.2x2`) → menu/sheet listing apps; opens other apps via universal link (`https://<app>.apollo-sfs.com`) if installed, else the website |
| Navbar | `NavigationStack` large title + toolbar items (bell, apps, profile) |
| Toasts | non-blocking banner at top, `UINotificationFeedbackGenerator` for success/error |

App icon: the sub-app glyph on white, 1024 × 1024, no transparency, no text beyond the glyph. Support Face ID/passcode lock for apps that show financial data.

## 10. Open items

1. Final Budj.It icon and wordmark (§6.2).
2. ~~How Budj.It signs in~~ — decided: redirect through Apollo SFS's login (`docs/auth_handoff.md`).
3. Whether to ship the shared `GET /api/v1/apps` endpoint now or keep the static list until the second sub-app.
4. Dark mode — platform-wide decision, currently out of scope.
