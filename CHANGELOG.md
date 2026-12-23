# Changelog

All notable changes to this project will be documented in this file.

The format is based on [Keep a Changelog](https://keepachangelog.com/en/1.1.0/)
and [Common Changelog](https://common-changelog.org/),
and this project adheres to [Semantic Versioning](https://semver.org/spec/v2.0.0.html).

## [Unreleased]

### Added

- **Cleveland Museum of Art fallback & Art diagnostics:** Added automatic fallback to the Cleveland Museum of Art Open Access API (`openaccess-api.clevelandart.org`, CC0 public domain) when `api.artic.edu` fails or returns `HTTP 403` from cloud egress IPs, sent `AIC-User-Agent`, logged response `Server`/`CF-Ray`/body diagnostics on non-200 responses, and mapped `slog` `level` to Cloud Logging `severity`.
- **Debugging Journal:** Added `docs/debugging-journal.md` to track real-world API quirks and production fixes over time.
- **Secret Manager sync & least-privilege Cloud Run Job deployment:** Added `deploy/sync-secrets.sh` (`make sync-secrets`) to idempotently create or reuse Google Secret Manager secrets from local `.env` using in-memory SHA-256 comparison without printing values, plus `make run-job` for on-demand job verification.
- **Vertex AI ADC & Gmail SMTP Cloud Run support:** Updated `deploy/deploy-cloud-run-job.sh` and `Makefile` to run under a dedicated `daily-commonplace-job` service account with per-secret `roles/secretmanager.secretAccessor`, `roles/aiplatform.user` (eliminating static `GEMINI_API_KEY` secrets on Cloud Run), scoped `roles/run.invoker`, `GEMINI_MODEL` read from `.env` (defaulting to `gemini-4-hydrogen` on Vertex AI `global` endpoint), and Gmail SMTP or Resend mailer selection.

### Security

- **Bounded edition cache, date window, and refresh authentication:** Replaced the unbounded `NewsletterService.cache` map with a standard-library `container/list` LRU cache with configurable cap (`CACHE_MAX_ENTRIES`, default 32) and TTL (`CACHE_TTL`, default 24h), added in-flight singleflight coalescing and per-date refresh cooldown (`REFRESH_COOLDOWN`, default 1m) in `internal/service`, enforced a `[today - 30d, today + 1d]` date window across preview/API/send endpoints, required `Authorization: Bearer <SEND_AUTH_TOKEN>` for `?refresh=true` whenever `SEND_AUTH_TOKEN` is configured, and updated the preview toolbar to show date picker bounds and an auth-required regeneration indicator.
- **Local Docker build context & Cloud Run `.env` isolation:** Added `.dockerignore` excluding `.env` and local artifacts from Docker build layers, and updated `config.Load()` to skip reading `.env` whenever `CLOUD_RUN_JOB` or `K_SERVICE` is set.

### Fixed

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
