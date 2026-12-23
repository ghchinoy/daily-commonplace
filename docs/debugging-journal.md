# Debugging Journal

A chronological log of live production quirks, API surprises, and fixes encountered while running **The Daily Commonplace** locally and as a scheduled Google Cloud Run Job.

---

## 2026-12-23 — WCAG 2.2 Accessibility: Redundant Image Links, Alt Text & Preview JSON Link

- **Symptom:** A DOM accessibility audit of `GET /` flagged duplicate adjacent links on every newsletter section because featured `<img>` elements were wrapped in `<a>` tags reusing raw `ImageAlt` strings (such as AIC's generic `"A work made of oil on canvas."`) as their sole accessible link name, while the sticky preview toolbar rendered a bare `"JSON"` link with `target="_blank"` and no `rel="noopener noreferrer"` or new-tab notice.
- **Root cause:** `internal/render/templates/newsletter.html` duplicated `GoDeeperURL`/`VideoURL` on the featured image right below the linked `<h2>` headline, source builders passed raw museum/API metadata directly into `ImageAlt`, and `injectPreviewToolbar` in `internal/server/server.go` omitted `rel` and new-tab context.
- **Fix:**
  - Removed the redundant anchor wrapper around featured `<img>` elements in `internal/render/templates/newsletter.html` while keeping the table layout, inline styles, headline link, `"Watch today's featured video"` callout, and Go Deeper link intact.
  - Added `internal/sources/alttext.go` and wired alt-text normalization into `artic.go`, `nasa.go`, and `wikipedia.go` to preserve genuine visual descriptions, enrich generic medium-only strings with title/creator/medium, label NASA video thumbnails clearly, and render `alt=""` when the visible caption already conveys equivalent text.
  - Updated the browser-only preview toolbar JSON link in `internal/server/server.go` with `rel="noopener noreferrer"`, visible `"View issue JSON ↗"` text, and scoped `.cp-sr-only` `"(opens in new tab)"` text.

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
