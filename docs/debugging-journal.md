# Debugging Journal

A chronological log of live production quirks, API surprises, and fixes encountered while running **The Daily Commonplace** locally and as a scheduled Google Cloud Run Job.

---

## 2026-12-27 — Preview Clickjacking Headers, Auth-Mode Recipient Redaction & `autocomplete="email"`

- **Symptom:** `commonplace serve` responses lacked clickjacking framing headers (`X-Frame-Options` / `frame-ancestors`), allowing an untrusted page to iframe `GET /` and trigger same-origin `POST /send` clicks in loopback mode; unauthenticated `GET /` pre-filled `EMAIL_TO` even when `SEND_AUTH_TOKEN` was set; and `#cp-to` omitted `autocomplete="email"` (WCAG 2.2 SC 1.3.5).
- **Fix:** Added `securityHeadersMiddleware` (`X-Frame-Options: DENY` and `Content-Security-Policy: frame-ancestors 'none'`) in `internal/server/server.go`, redacted `defaultTo` from `#cp-to` (switching its placeholder to `Default recipient (or enter email)`) whenever `SEND_AUTH_TOKEN` is configured while keeping localhost prefill intact, and added `autocomplete="email"` to `#cp-to`. Added regression assertions in `internal/server/server_test.go`.

---

## 2026-12-24 — Compact Gemini Prompt, Single-Fetch APOD Fallback, Secret Redaction, Server Timeouts & Semantic Landmarks

- **Symptoms:**
  1. `buildEditorialPrompt` pretty-printed full `model.SourceItem` structs (including unused image URLs and metadata) into Gemini prompts.
  2. NASA APOD outages triggered up to 4 sequential HTTP calls (dated API → undated API retry even on `HTTP 500` → 2 separate RSS downloads on a date miss), risking up to 60s of the 90s Cloud Run Job budget.
  3. Raw `*url.Error` messages and HTTP handler `502` JSON bodies could expose `NASA_API_KEY` or `GEMINI_API_KEY` query strings and upstream error internals; `runServe`'s `http.Server` omitted `ReadTimeout`, `WriteTimeout`, and `IdleTimeout`.
  4. The newsletter template and preview page lacked semantic landmarks (`<header>`, `<main>`, `<footer>`, `<nav>`), a skip link, and a visible label on `#cp-to`.
- **Fixes:**
  - Projected only editorial prose fields via `promptSourceItem` + compact `json.Marshal` in `internal/editorial/writer.go`; gated undated APOD retries on `400`/`404` (`apodStatusError`) and extracted single-fetch `fetchAPODFeedItems` in `internal/sources/nasa.go`.
  - Sent `GEMINI_API_KEY` via `x-goog-api-key`, redacted query/fragment/userinfo from `*url.Error` in `writer.go` and `nasa.go`, sanitized all 5 HTTP handler error responses (`502`/`408`) in `internal/server/server.go`, and added `newHTTPServer` timeouts (`ReadHeaderTimeout: 10s`, `ReadTimeout: 15s`, `WriteTimeout: 120s`, `IdleTimeout: 60s`) in `cmd/commonplace/main.go`.
  - Added email-safe `<header>`, `<main id="main-content" tabindex="-1">`, `<footer>`, `<blockquote>` pull-quotes, and closing `<h2>` in `internal/render/templates/newsletter.html`, plus a skip link, `<nav aria-label="Preview toolbar">`, and visible `<label for="cp-to">Recipient</label>` in `internal/server/server.go`. Added regression tests across `writer_test.go`, `sources_test.go`, `renderer_test.go`, `server_test.go`, and `main_test.go`.

---

## 2026-12-24 — Preview Toolbar Accessibility (Contrast, Date Form, ARIA Live Regions) & `.gcloudignore` Dotenv Exclusion

- **Symptom:** The browser-only preview toolbar in `internal/server/server.go` used low-contrast `#4A453F` control borders and an unstyled dark calendar icon (failing WCAG 2.2 SC 1.4.11), navigated immediately on `#cp-date` `onchange` while keyboard users edited date segments (failing SC 3.2.2), and updated `#cp-status` without ARIA live regions or `aria-busy` state (failing SC 4.1.3). Separately, `.gcloudignore` excluded `.env` and `*.local` but omitted `.env.*` / `!.env.example`, risking Cloud Build uploads of custom dotenv files like `.env.staging`.
- **Root cause:** `injectPreviewToolbar` predated the WCAG 2.2 pass and `.gcloudignore` was not kept in sync with `.gitignore` and `.dockerignore`.
- **Fix:** Updated `#commonplace-preview-bar` in `internal/server/server.go` to use `#8A8177` borders, `color-scheme: dark`, and `2px solid #FAF8F5` `:focus-visible` outlines; wrapped `#cp-date` in an explicit `<form method="GET" action="/">` with a visible label and `Load` submit button; added polite (`#cp-status`) and assertive (`#cp-error`) ARIA live regions plus `aria-busy` toggling in `cpSendEmail()`; and added `.env.*` / `!.env.example` to `.gcloudignore`. Locked in with regression assertions in `internal/server/server_test.go`.

---

## 2026-12-23 — Coalescing Concurrent Cold-Cache Edition Builds

- **Symptom:** Concurrent cold-cache requests for the same uncached newsletter date across `GET /`, `GET /text`, `GET /api/newsletter`, and `POST /send` duplicated external API calls and Gemini synthesis (`10` concurrent requests ran `30` source fetches and `10` compose calls instead of `3` and `1`).
- **Root cause:** `NewsletterService.FetchEdition` released `s.mu.RLock()` immediately on a `s.cache[key]` miss without tracking in-flight builds per date key, allowing every concurrent caller to run `Sources.FetchAll`, `Writer.Compose`, and `Renderer.Render` independently.
- **Fix:** Added an in-memory `inFlight map[string]*inFlightEdition` guarded by `s.mu` in `internal/service/service.go` using only Go standard library packages (`sync`, `context`). The first cold-cache caller launches the build in a goroutine with a detached context (`context.WithoutCancel(ctx)` bounded by `GenerationTimeout`, defaulting to `90s`), while concurrent callers for the same date wait on `select { case <-call.done: ... case <-ctx.Done(): ... }`. Errors and panics clean up `inFlight[key]` and unblock all waiters, distinct dates build in parallel, and `refresh=true` bypasses the cache to start a fresh build. Locked in with concurrency, cancellation, refresh, multi-date, and error/panic regression tests in `internal/service/service_test.go`.

---

## 2026-12-23 — GCP Metadata Token Caching & Bounded 3s Timeout in `EditorialWriter`

- **Symptom:** `EditorialWriter.resolveGeminiEndpoint` called `fetchGCPMetadataToken` on every Vertex AI `Compose` request, discarding `expires_in` and reusing the 60-second Gemini `http.Client`, causing redundant metadata round-trips in long-running `serve` sessions and up to a 60-second stall before falling back to `template-fallback` if the metadata server was unreachable or slow.
- **Root cause:** `fetchGCPMetadataToken` did not cache tokens or apply a dedicated short context timeout to the metadata server request.
- **Fix:** Added mutex-protected in-memory caching (`expires_in - 60s`, skipping `expires_in <= 60`) and a 3-second context timeout (`metadataTokenTimeout`) in `internal/editorial/writer.go`, with in-memory regression tests covering token reuse, expiry refresh, short-TTL handling, concurrent access, and fast timeout fallback in `internal/editorial/writer_test.go`.

---

## 2026-12-23 — WCAG 2.2 Accessibility: Redundant Image Links, Alt Text & Preview JSON Link

- **Symptom:** A DOM accessibility audit of `GET /` flagged duplicate adjacent links on every newsletter section because featured `<img>` elements were wrapped in `<a>` tags reusing raw `ImageAlt` strings (such as AIC's generic `"A work made of oil on canvas."`) as their sole accessible link name, while the sticky preview toolbar rendered a bare `"JSON"` link with `target="_blank"` and no `rel="noopener noreferrer"` or new-tab notice.
- **Root cause:** `internal/render/templates/newsletter.html` duplicated `GoDeeperURL`/`VideoURL` on the featured image right below the linked `<h2>` headline, source builders passed raw museum/API metadata directly into `ImageAlt`, and `injectPreviewToolbar` in `internal/server/server.go` omitted `rel` and new-tab context.
- **Fix:**
  - Removed the redundant anchor wrapper around featured `<img>` elements in `internal/render/templates/newsletter.html` while keeping the table layout, inline styles, headline link, `"Watch today's featured video"` callout, and Go Deeper link intact.
  - Added `internal/sources/alttext.go` and wired alt-text normalization into `artic.go`, `nasa.go`, and `wikipedia.go` to preserve genuine visual descriptions, enrich generic medium-only strings with title/creator/medium, label NASA video thumbnails clearly, and render `alt=""` when the visible caption already conveys equivalent text.
  - Updated the browser-only preview toolbar JSON link in `internal/server/server.go` with `rel="noopener noreferrer"`, visible `"View issue JSON ↗"` text, and scoped `.cp-sr-only` `"(opens in new tab)"` text.

---

## 2026-12-23 — Preview Toolbar `scroll-padding-top` Sync & Mobile Unstick (WCAG 2.2 SC 2.4.11)

- **Symptom:** During keyboard `Shift+Tab` navigation on `GET /`, `#commonplace-preview-bar` (`position: sticky; top: 0; z-index: 9999`) completely hid focused newsletter links behind its 114px wrapped bar at `390×844` and partially obscured linked images at `1280×800`, violating WCAG 2.2 SC 2.4.11 (Focus Not Obscured — Minimum) and Common Failure F110.
- **Root cause:** `injectPreviewToolbar` in `internal/server/server.go` pinned `#commonplace-preview-bar` with `position: sticky` without setting `scroll-padding-top` on `html` or unsticking the wrapped bar on narrow viewports.
- **Fix:** Added `html { scroll-padding-top: var(--cp-bar-height, 72px); }`, added a `@media (max-width: 640px)` rule setting `#commonplace-preview-bar` to `position: static` and `scroll-padding-top: 0`, and extended the inline preview script to observe `#commonplace-preview-bar` with `ResizeObserver` (and `window` `resize`) to sync `--cp-bar-height` to `Math.ceil(height) + 8` px while sticky or `0px` otherwise. Extended `TestServer_Endpoints` to verify both the injected preview rules and that `GET /text` and rendered email HTML remain clean.

---

## 2026-12-23 — Hardening `POST /send` Auth, CSRF Protection, Recipient Allowlist & Loopback Bind

- **Symptom:** `commonplace serve` bound all interfaces (`":" + cfg.Port`) even for local preview sessions, while `POST /send` failed open when `SEND_AUTH_TOKEN` was empty, accepted URL query parameters (`?to=...&date=...`) with `Content-Type: text/plain` and cross-origin headers, used `strings.TrimPrefix` for Bearer auth, and passed arbitrary `to` overrides directly to the configured mailer.
- **Root cause:** Local-first defaults lacked explicit interface binding, CSRF origin checks, strict JSON/header parsing, and recipient allowlisting.
- **Fix:**
  - Added `HOST` config (defaulting to `127.0.0.1`, or `0.0.0.0` when `K_SERVICE` is set), bound `net.JoinHostPort(cfg.Host, cfg.Port)` in `cmd/commonplace/main.go`, and refused non-loopback startup unless `SEND_AUTH_TOKEN` is configured.
  - Wrapped the HTTP mux in `internal/server/server.go` with Go's standard `http.NewCrossOriginProtection()`, required `Content-Type: application/json` with strict JSON decoding, rejected query parameters on `POST /send`, and switched Bearer parsing to `strings.CutPrefix`.
  - Restricted HTTP `POST /send` `to` overrides via `NewsletterService.ResolveAllowedRecipient` to `EMAIL_TO` or `ALLOWED_SEND_RECIPIENTS` (preserving direct CLI `commonplace job --to` overrides), and updated the browser preview toolbar to prompt for `SEND_AUTH_TOKEN` when required.

---

## 2026-12-23 — Newsletter HTML WCAG 2.2 Color Contrast & Centralized Palette Tokens

- **Symptom:** Automated axe-core WCAG 2.2 Level A/AA audits on `GET /` flagged 9 serious `color-contrast` violations in `internal/render/templates/newsletter.html`: `#8A8177` on `#FFFFFF` (3.83:1) for masthead metadata and image captions, `#8A8177` on `#FCFBF9` (3.70:1) for the `UNTIL TOMORROW` closing eyebrow, `#9A9187` on `#FFFFFF` (3.10:1) for the footer colophon, and unhidden `#C4B9AA` decorative middle dots (1.93:1).
- **Root cause:** Hex color literals were duplicated directly across inline `style` attributes in `newsletter.html` with no automated contrast guardrail, and the decorative opening divider lacked `aria-hidden="true"` (WCAG 2.2 SC 1.1.1 Situation F).
- **Fix:** Introduced a semantic `render.Palette` struct (`DefaultPalette()`) in `internal/render/renderer.go` passed into `newsletter.html` so Go's `html/template` renders email-safe literal inline hex values (zero CSS custom properties). Mapped masthead metadata, image captions, and the closing eyebrow to `#6D665E` (5.66:1 on `#FFFFFF`, 5.47:1 on `#FCFBF9`), mapped the footer colophon to `#756D64` (5.09:1 on `#FFFFFF`, 4.92:1 on `#FCFBF9`), added `aria-hidden="true"` to the decorative opening divider, and locked in WCAG 2.2 relative luminance contrast tests using only the Go standard library in `internal/render/renderer_test.go`.

---

## 2026-12-23 — Context-Aware SMTP Client & Stalled Relay Cancellation

- **Symptom:** `SMTPMailer.Send` discarded its `context.Context` parameter and called `net/smtp.SendMail`, which dials and runs SMTP commands without deadlines or cancellation support. A stalled SMTP relay could hang past both the `POST /send` request context and the 90s `runJob` timeout until the remote peer closed the socket.
- **Root cause:** `net/smtp.SendMail` does not accept a `context.Context` or configure `net.Conn` deadlines, leaving blocked reads uninterruptible when callers cancel or time out.
- **Fix:** Replaced `smtp.SendMail` in `internal/mailer/smtp.go` with an injectable `dialContext` (`net.Dialer` with 20s default timeout), connection deadlines (`ctx.Deadline()` or 20s default), a `context.AfterFunc` callback that sets an immediate deadline and closes the connection on cancellation, and the standard `smtp.NewClient` sequence (`STARTTLS`, `AUTH`, `MAIL`, `RCPT`, `DATA`, `QUIT`). Added in-memory `net.Pipe` regression tests in `internal/mailer/mailer_test.go` (zero live network sockets) verifying 30ms stall cancellation, early cancellation skipping dial, mid-flight cancellation, and end-to-end MIME delivery.

---

## 2026-12-01 — Art Institute Cloud Run `403`, Diagnostic Logging & Cleveland Museum Fallback

- **Symptom:** The first scheduled 7:00 AM Cloud Run Job (`daily-commonplace-66s22`) ran on time with `vertex-ai:gemini-4-hydrogen` and delivered Space (*A Year of Sunspots*) and History (*Archie MacLaren*), but dropped the Art pillar with `art: artic api returned status 403` (despite `api.artic.edu` returning `200 OK` locally).
- **Logging improvements:**
  - Added `page`, `Server`, `CF-Ray`, `Content-Type`, and a truncated response body snippet to non-200 errors in `internal/sources/artic.go` so Cloud Logging distinguishes Cloudflare WAF challenges on GCP egress IPs from AIC API errors.
  - Added `AIC-User-Agent` header per the Art Institute of Chicago API guidelines.
  - Mapped `slog`'s `level` attribute to Cloud Logging's `severity` field (`WARN` → `WARNING`) in `cmd/commonplace/main.go` so Cloud Logging displays native severity badges.
- **Resilience fix:** Added an automatic fallback in `internal/sources/artic.go` to the **Cleveland Museum of Art Open Access API** (`openaccess-api.clevelandart.org`, CC0 public domain, 41,900+ artworks with imagery) whenever `api.artic.edu` fails, locked in with `TestArticSource_FallsBackToClevelandMuseumOn403`.

---

## 2026-11-30 — Vertex AI `global` Endpoint, Art Institute 1,000-Result Cap & NASA APOD Migration

- **Vertex AI `gemini-4-hydrogen` location (`HTTP 404` → `HTTP 200`):**
  - `deploy/deploy-cloud-run-job.sh` originally defaulted to `gemini-2.5-flash` in `us-central1`. Switching to `gemini-4-hydrogen` returned `404` on `us-central1-aiplatform.googleapis.com` because newer Gemini models are served on the `global` Vertex endpoint (`https://aiplatform.googleapis.com/v1/projects/.../locations/global/...`).
  - Updated `internal/editorial/writer.go` to omit the region hostname prefix when `GOOGLE_CLOUD_LOCATION=global` and updated `deploy/deploy-cloud-run-job.sh` to read `GEMINI_MODEL` from `.env` with `VERTEX_LOCATION=global`.
- **Art Institute of Chicago pagination cap (`HTTP 403` on 1/3 of dates):**
  - `artic.go` hashed dates across `pages 1..60` with `limit=25`, exceeding AIC's 1,000-result ceiling (`page * limit > 1000`) on pages `41..60` (e.g., `2026-11-30` hashed to `page=54`).
  - Capped page selection to `articMaxPages = 40` (`1..40 × 25 = 1,000`) and added a 365-day regression test (`TestArticSource_PaginationStaysWithin1000ResultCap`).
- **NASA APOD migration to `science.nasa.gov/apod/`:**
  - The legacy `api.nasa.gov/planetary/apod` endpoint returned `title: "NASA Science"`, `nasa-logo@2x.png`, or intermittent `HTTP 500` errors, while the HTML fallback scraped a Dragonfly mission promo card from the new `science.nasa.gov` navigation menu.
  - Added enrichment and direct fallback to NASA's official `https://science.nasa.gov/feed/apod-basic/` XML feed and tightened `extractAPODPageImage` to HTML-unescape URLs and prefer `/cds/apod/` paths.
