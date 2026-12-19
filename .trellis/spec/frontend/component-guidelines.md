# Component Guidelines

> How components are built in this project.

---

## Overview

Vue 3 SFC (`<script setup>`), TypeScript strict, no UI library. Two component tiers:

- `components/ui/` — business-free primitives: `ToggleSwitch`, `AppSelect`, `OverflowMenu`, `FilterChip`, `SearchInput`, `LoadingSpinner`, `EmptyState`, `PageHeader`, `MetricStrip`, `SegmentedControl`, plus `composables.ts`.
- `components/` — app-level shared components: `DataTable`, `TablePaginator`, `ModalDialog`, `ConfirmDialog`, `StatusBadge`, `ProgressBar`, `MetricBar`, `RankList`, `ErrorBanner`, `CopyText`, `AppLayout`, `MenuSearch`, form dialogs, `user/*` panels.

---

## Component Structure

- SFC with `<script setup lang="ts">`; scoped styles; zh-CN UI text.
- Icons come from `lucide-vue-next` only (tree-shaken) — never inline hand-written SVG paths.
- Shared cross-component CSS primitives live in `styles/base.css` (`.chip`, `.kbd`, `.skeleton`, `.stat-skeleton`/`.skeleton-line`/`.skeleton-value`, `.menu-list`, `.toggle-row`, `.info-grid`, `.card-head`, `.card-head-actions`, `.card.compact`, `.status-dot`, `.actions`, `.table-toolbar`). Never re-define these in scoped styles — that copy-paste pattern was explicitly eliminated.
- `.card.compact` is the only way to shrink a card's padding (`--card-padding`) for dense two-column panels; do not re-declare `--card-padding` in a scoped `.card`.
- `.card-head` is globally responsive at `max-width: 560px` (stacks to a column) — do not add a per-component `.card-head` media block.
- `.card-head-actions` is the shared right-aligned action group inside `.card-head` (has `margin-left: auto`); page/panel-specific mobile overrides may still target it in scoped CSS.
- `.status-dot` (8px circle) is the shared dot primitive; use the tone modifiers `.success/.warning/.danger/.primary/.muted/.purple/.info` instead of a local dot class.
- Async error banners must carry `role="alert"`; scrollable `DataTable` regions must expose `role="region"` + `tabindex="0"` + `aria-label` (pass `ariaLabel` for multiple tables on one page).

## Props Conventions

- Typed props via `withDefaults(defineProps<{...}>(), ...)`; `v-model` via `defineModel` or `modelValue` + `update:modelValue`.
- Generic components keep the `T extends Record<string, unknown>` + typed slots pattern (`DataTable`, `AppSelect`).
- Every page header uses `PageHeader` (`title` + `subtitle` + `#actions`); do not hand-roll `.page-header` markup. Detail pages pass `backTo`/`backTitle` for the prominent outlined icon-plus-text return command. Put a resource `StatusBadge` in `#title-extra` so status stays adjacent to the wrapping resource name instead of drifting into the action group.
- `MetricStrip` accepts typed `MetricStripItem[]` (`key`, `label`, `value`, optional `hint`/Lucide `icon`/semantic `tone`, optional `bar: { percent?, tone? }` for a bottom accent bar) and owns the compact 5 -> 3 -> 2 -> 1 column reflow. It renders each metric as its own card (lg radius, card shadow, tone-colored top-right icon); do not recreate metric cards in pages.
- `StatusBadge` tones come from `utils/labels.ts` `Tone` (`success | warning | danger | muted | primary | purple`). `success` and `purple` are solid-filled capsules (white text on `--color-success-solid` / `--color-badge-purple-solid`); the rest stay soft-tinted. Badges are capsule-shaped (`--radius-full`).
- `SegmentedControl` (`items` + `v-model`, generic over `T extends string`) is the only segmented/toggle-group control — do not hand-roll range switches in pages.
- `RankList` is the shared ranked-list component (`items: RankListItem[]` with `key`/`name`/`sub?`/`value`/`percent`, plus `loading`/`emptyText`): rank badge (top-3 solid primary), ellipsis name, right-aligned tabular-nums value + percent, per-row `ProgressBar`, skeleton loading, `EmptyState` empty state. Dashboard rankings derive from the already-fetched `DashboardUserTraffic` response via computed aggregation — no extra fetches.
- `TopHostsRank` ranks visited sites (`items: TopHost[]`). `activeKey` is the key of the row whose filter is currently applied (compared with `host.dest_host`), and `select` emits the whole `TopHost` row — callers need `service_key` and the display name, not just a string. Render a row's name and tooltip as `host.service ?? host.dest_host`: a row that merges one service's IPs carries the placeholder key `service:<key>` in `dest_host` (see backend `telemetry-visits-guidelines.md`), which must never reach the UI.
- Visit records render their destination through `VisitTargetCell` (`host`, `port`, optional `service`); do not format `dest_host` in a page. The service filter and the domain search are mutually exclusive in `VisitsPage` and `user/UserVisits`: the backend ANDs `host` with `service`, and a record cannot be both a domain and a service IP.

## DataTable v2 contract

- `rowKey: (row: T) => string | number` is **required** — index keys are forbidden (they glitch under polling refresh).
- Optional: `selectable` + `v-model:selected`, `sortKey`/`sortDir` + `@sort` (sorting logic stays in the page), `row-extra` slot + `row-click` (dashboard drill-down), `bordered` (default `true` = table sits in its own `.table-box` rounded border; pass `false` when the table is already inside a `.card` to avoid a double border).
- There is **no `#toolbar` slot**: list pages render a `.table-toolbar` row (with `SearchInput` + `FilterChip`) above the table, outside any card (shadcn-admin layout). `SearchInput` owns the 300ms debounce and emits `search`; do not add a second debounce/watch in the page.
- Loading renders skeleton rows; empty renders `EmptyState`; both are built in — pages must not render their own "加载中…" text.

## Overlays (selects, menus, dialogs)

- Floating panels (AppSelect, OverflowMenu, FilterChip) use the shared composables in `components/ui/composables.ts`: `useFloatingPanel` (fixed positioning + viewport flip/clamp), `useClickOutside`, `useFocusTrap`, `useScrollLock`, and the dialog stack (`pushDialog`/`isTopDialog`) so Esc closes only the top-most dialog.
- All overlays must support: outside-click close, Esc close, keyboard navigation (↑↓/Enter/Space).
- `ModalDialog`: title id via `useId()` (never a hard-coded id — pages mount multiple dialogs), focus trap + scroll-lock on mount, focus restore on close, right-aligned `#footer`.
- `AppLayout` mobile navigation is also a stacked dialog overlay: activate its focus trap and scroll lock only below `900px` while open, close it after route changes, and keep the closed sidebar inert. Do not fork separate mobile navigation markup.

## Styling Patterns

- Semantic tokens only (see directory-structure.md Visual System); every new token ships a `[data-theme='dark']` override.
- No inline `style=""` except dynamic bindings (widths, positions).
- `.card + .card` adds a stacked-card `margin-top` (base.css). Cards laid out **side by side** in a grid must opt out through their grid owner (the existing `.two-col` rule is the reference), otherwise later cards are pushed down inside their cells.
- State feedback trio is mandatory on every data view: loading → `LoadingSpinner`/skeleton, empty → `EmptyState`, error → `ErrorBanner`. Ad-hoc `text-danger` blocks are forbidden.

## Accessibility

- Dialogs: `role="dialog"`, `aria-modal="true"`, `aria-labelledby` pointing at the visible title.
- Mobile navigation drawer: `role="dialog"` + `aria-modal="true"` only while open, an `aria-controls`/`aria-expanded` trigger, and focus restoration through the shared trap.
- Toggles: `role="switch"` with keyboard support (native `<button>`).
- Selects/menus: `aria-haspopup="listbox"`, `role="option"`, visible focus state via `--color-focus-ring`.

## Common Mistakes

- Hand-rolling a table instead of `DataTable` (DashboardPage pre-overhaul; ~130 lines of duplicated CSS deleted).
- Copy-pasting `.eyebrow`/`.toolbar-label`/`.card-head` into pages — these are shared now; duplication is a review blocker.
- Calling `getDashboard()` from individual pages or starting page-local overview intervals — consume `stores/overview.ts` so requests are deduplicated and polling pauses in hidden tabs.
- `window.confirm` for destructive actions — always `ConfirmDialog`.
- Button loading as text swap ("保存中…") — use the spinner + `is-loading` class.
- Echoing a stored secret/value into an edit form and then always re-submitting it: the backend treats a supplied field as a change (e.g. `PUT /api/custom-nodes/:id` clears the fetch cache whenever `content` is present). Keep the originally-echoed value and submit the field **only when it actually differs**, so blank/unrelated edits do not trigger side effects. See `CustomNodeFormDialog.vue`.
- Regression tests in `web/tests/regressions.test.mjs` that only inspect exported constants (option arrays, label maps): reverting the template binding that consumes them (e.g. `:items="defaultExitKindItems"` → `:items="exitKindItems"`) leaves the test green while the UI regresses. Assert the binding in the `.vue` source with `assert.match` as well — see the existing source-level checks in that file.
