# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and [Common Changelog](https://common-changelog.org/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

## [0.2.0] - 2026-12-27

_Production hardening, WCAG 2.2 accessibility, performance, and extensibility release._

### Added

- **"Make It Your Own" extension guide:** Added a `Make It Your Own` call-to-action section to `README.md` and a companion `docs/extending-the-commonplace.md` guide covering new pillars (`sources.Source`), pillar-discovery Agent Skills, read-aloud micro-podcasts with Gemini TTS and Lyria, voice/palette customization, and alternative delivery channels.
- **SMTP STARTTLS & CLI job regression tests, Stitch config hygiene:** Added in-memory `crypto/tls` + `net.Pipe` `STARTTLS` and Gmail envelope-rewrite tests (`internal/mailer/mailer_test.go`), `mailer.New` provider-selection tests, and `cmd/commonplace` `runJob` / `resolveMode` / Cloud Logging severity tests (`cmd/commonplace/main_test.go`). Ignored local `.stitch.json` workspace config in `.gitignore`, `.dockerignore`, and `.gcloudignore`.
- **Cleveland Museum of Art fallback & Art diagnostics:** Added automatic fallback to the Cleveland Museum of Art Open Access API (`openaccess-api.clevelandart.org`, CC0 public domain) when `api.artic.edu` fails or returns `HTTP 403` from cloud egress IPs, sent `AIC-User-Agent`, logged response `Server`/`CF-Ray`/body diagnostics on non-200 responses, and mapped `slog` `level` to Cloud Logging `severity`.
- **Debugging Journal:** Added `docs/debugging-journal.md` to track real-world API quirks and production fixes over time.
- **Secret Manager sync & least-privilege Cloud Run Job deployment:** Added `deploy/sync-secrets.sh` (`make sync-secrets`) to idempotently create or reuse Google Secret Manager secrets from local `.env` using in-memory SHA-256 comparison without printing values, plus `make run-job` for on-demand job verification.
- **Vertex AI ADC & Gmail SMTP Cloud Run support:** Updated `deploy/deploy-cloud-run-job.sh` and `Makefile` to run under a dedicated `daily-commonplace-job` service account with per-secret `roles/secretmanager.secretAccessor`, `roles/aiplatform.user` (eliminating static `GEMINI_API_KEY` secrets on Cloud Run), scoped `roles/run.invoker`, `GEMINI_MODEL` read from `.env` (defaulting to `gemini-4-hydrogen` on Vertex AI `global` endpoint), and Gmail SMTP or Resend mailer selection.

### Security

- **Preview clickjacking protection & recipient redaction:** Added `X-Frame-Options: DENY` and `Content-Security-Policy: frame-ancestors 'none'` middleware to `(*Server).Handler()`, and omitted pre-filling `EMAIL_TO` in `#cp-to` on unauthenticated `GET /` responses whenever `SEND_AUTH_TOKEN` is configured (preserving local loopback prefill and default-recipient fallback on `POST /send`).
- **API key redaction, sanitized HTTP errors & `http.Server` timeouts:** Moved `GEMINI_API_KEY` from query strings to the `x-goog-api-key` header in `EditorialWriter`, redacted URL query/fragment/userinfo from `*url.Error` values in both `EditorialWriter` and `NASASource` so API keys never leak into logs or errors, sanitized all 5 HTTP handler error responses in `internal/server/server.go`, returned `HTTP 408` on request-body read timeouts in `POST /send`, and configured `ReadTimeout` (`15s`), `WriteTimeout` (`120s`), and `IdleTimeout` (`60s`) alongside `ReadHeaderTimeout` (`10s`) on `http.Server` in `cmd/commonplace/main.go`.
- **Cloud Build dotenv variant exclusion:** Added `.env.*` and `!.env.example` rules to `.gcloudignore` (matching `.gitignore` and `.dockerignore`) so environment-specific secret files (e.g., `.env.staging`, `.env.prod`) are never uploaded by `gcloud builds submit`.
- **Hardened `commonplace serve` bind address, CSRF protection, and `POST /send` authorization:** Defaulted `HOST` to loopback (`127.0.0.1` locally, `0.0.0.0` on Cloud Run via `K_SERVICE`), refused non-loopback startup when `SEND_AUTH_TOKEN` is unset, wrapped routes with `http.NewCrossOriginProtection()`, required `Content-Type: application/json` and valid JSON bodies without URL query parameters on `POST /send`, enforced an exact `Bearer ` prefix via `strings.CutPrefix`, restricted HTTP `POST /send` `to` overrides to `EMAIL_TO` or `ALLOWED_SEND_RECIPIENTS` (preserving CLI `commonplace job --to`), and updated the preview toolbar to prompt for `SEND_AUTH_TOKEN` when required.
- **Local Docker build context & Cloud Run `.env` isolation:** Added `.dockerignore` excluding `.env` and local artifacts from Docker build layers, and updated `config.Load()` to skip reading `.env` whenever `CLOUD_RUN_JOB` or `K_SERVICE` is set.

### Fixed

- **Preview recipient input autocomplete (WCAG 2.2 SC 1.3.5):** Added `autocomplete="email"` to `#cp-to` in `injectPreviewToolbar` (`internal/server/server.go`).
- **Compact Gemini prompt & single-fetch NASA APOD fallback:** Projected only the 8 editorial fields (`promptSourceItem`) into compact `json.Marshal` inside `buildEditorialPrompt` (removing unused media URLs and metadata while preserving Go-side URL grounding), gated NASA APOD undated endpoint retries on `400`/`404` status codes via a typed `apodStatusError`, and parsed NASA's `apod-basic` RSS feed once in memory (cutting worst-case outage fallbacks from 4 HTTP requests to 2).
- **Email-safe landmarks, preview skip link & persistent recipient label (WCAG 2.2):** Wrapped masthead, main content (`<main id="main-content" tabindex="-1">`), and footer colophon in semantic `<header>`/`<main>`/`<footer>` landmarks with `<blockquote>` pull-quotes and a closing `<h2>` in `internal/render/templates/newsletter.html`, converted `#commonplace-preview-bar` into a labeled `<nav>` landmark with a focus-visible skip link, and added a visible `<label for="cp-to">Recipient</label>` to the preview toolbar.
- **Preview toolbar WCAG 2.2 contrast, date form, and ARIA live regions:** Raised `#commonplace-preview-bar` control borders to `#8A8177`, enabled `color-scheme: dark` for native date picker icons, and added a `2px solid #FAF8F5` `:focus-visible` indicator (SC 1.4.11 / 2.4.7); replaced `#cp-date`'s inline `onchange` reload with an explicit `<form method="GET" action="/">`, visible label, and `Load` submit button (SC 3.2.2); and added polite (`#cp-status`) and assertive (`#cp-error`) ARIA live regions plus `aria-busy` toggling in `cpSendEmail()` (SC 4.1.3).
- **Edition cache stampede coalescing:** Added stdlib-only (`sync`, `context`) in-flight singleflight coalescing per date key in `NewsletterService.FetchEdition` so concurrent cold-cache requests across `/`, `/text`, `/api/newsletter`, and `/send` share a single source fetch, Gemini synthesis, and render pipeline without canceling sibling waiters when one caller disconnects. Added unit tests in `internal/service/service_test.go`.
- **GCP metadata token caching & bounded timeout:** Cached valid GCP metadata server access tokens in `EditorialWriter` until 60 seconds before expiry (`expires_in - 60s`, skipping short/zero/negative TTLs) and bounded metadata token requests to a 3-second context timeout so unreachable or stalled metadata servers fall back quickly to `template-fallback`. Added concurrent, expiry, and timeout regression tests in `internal/editorial/writer_test.go`.
- **Accessible featured images & preview toolbar JSON link (WCAG 2.2 Level A):** Removed the redundant `<a>` wrapper around featured `<img>` elements in `internal/render/templates/newsletter.html` (preserving headline, video, and Go Deeper links), normalized `ImageAlt` across Art Institute of Chicago, Cleveland Museum of Art, NASA APOD, and Wikipedia sources so generic medium strings are enriched or empty `alt=""` is rendered when captions convey equivalent text, and updated the browser-only preview toolbar JSON link to include `rel="noopener noreferrer"` and an accessible new-tab label (`View issue JSON (opens in new tab)`).
- **Preview toolbar focus visibility (WCAG 2.2 SC 2.4.11):** Updated `injectPreviewToolbar` in `internal/server/server.go` to set `html { scroll-padding-top: var(--cp-bar-height, 72px); }`, sync `--cp-bar-height` to `#commonplace-preview-bar`'s rendered height plus an 8px buffer via `ResizeObserver` and `resize`, and unstick `#commonplace-preview-bar` (`position: static`, `scroll-padding-top: 0`) at `max-width: 640px` so keyboard-focused links are never hidden behind the preview bar.
- **Newsletter HTML WCAG 2.2 color contrast & decorative divider:** Centralized all newsletter HTML hex color tokens in `render.Palette` (`DefaultPalette()`), updated masthead metadata, section image captions, and closing eyebrow to `#6D665E` (5.66:1 on `#FFFFFF`, 5.47:1 on `#FCFBF9`) and footer colophon to `#756D64` (5.09:1 on `#FFFFFF`, 4.92:1 on `#FCFBF9`), added `aria-hidden="true"` to the decorative opening middle-dot divider, and added zero-dependency WCAG 2.2 relative luminance contrast regression tests in `internal/render/renderer_test.go`.
- **Art Institute of Chicago pagination cap:** Capped deterministic date-seeded page selection in `ArticSource` to pages `1..40` (`limit=25`, 1,000 results max) so calendar dates no longer exceed the `/artworks/search` 1,000-result ceiling and fail with `HTTP 403`. Added a 365-day regression test verifying `page * limit <= 1000`.
- **NASA APOD migration & image selection:** Added enrichment and direct fallback to NASA's official `https://science.nasa.gov/feed/apod-basic/` RSS feed when the legacy `api.nasa.gov/planetary/apod` endpoint returns a generic `"NASA Science"` title, a default NASA logo asset, or an `HTTP 500` error.
- **NASA APOD HTML fallback scraper:** Updated `extractAPODPageImage` to HTML-unescape query parameters (`&amp;`) and prioritize APOD-specific image paths (`/cds/apod/` and `/apod/image/`) ahead of generic `<img>` tags so unrelated NASA Science navigation and mission promo cards are skipped. Added unit tests covering RSS enrichment, `HTTP 500` fallback, and promo-card filtering.
- **Context-aware SMTP delivery:** Replaced blocking `smtp.SendMail` in `SMTPMailer.Send` with `net.Dialer.DialContext`, connection deadlines (caller `ctx.Deadline()` or 20s default), `context.AfterFunc` cancellation hooks, and `smtp.NewClient` (`STARTTLS`, `AUTH`, `MAIL`, `RCPT`, `DATA`, `QUIT`) so stalled SMTP relays abort on caller context deadlines and cancellations. Added in-memory `net.Pipe` tests covering stalled relays, pre-canceled contexts, mid-flight cancellation, and full SMTP delivery.

## [0.1.0] - 2026-11-20

_Initial release._

### Added

- Zero-dependency pure Go binary (`commonplace`) supporting both `serve` (local HTTP preview server with sticky browser-only "Send to my inbox" toolbar and JSON API) and `job` (one-shot Google Cloud Run Job with Cloud Scheduler).
- Concurrent fetching across three public-knowledge pillars: Art Institute of Chicago (IIIF public-domain works), NASA Astronomy Picture of the Day (APOD), and Wikimedia REST API (Wikipedia Featured Article and *On This Day*).
- Gemini REST editorial synthesis (`GEMINI_API_KEY` or Vertex AI ADC) with structured JSON output, verified source/image URL preservation, and a deterministic template fallback.
- Embedded Substack-styled responsive HTML and multipart plain-text email templates (`go:embed`) with pluggable Resend, SMTP, and local dry-run mailers.
- Multi-stage distroless `Dockerfile`, `Makefile`, and `deploy/deploy-cloud-run-job.sh` for automated daily delivery on Cloud Run Jobs.

[Unreleased]: https://github.com/ghchinoy/daily-commonplace/compare/v0.2.0...HEAD
[0.2.0]: https://github.com/ghchinoy/daily-commonplace/releases/tag/v0.2.0
[0.1.0]: https://github.com/ghchinoy/daily-commonplace/commit/19981bd
