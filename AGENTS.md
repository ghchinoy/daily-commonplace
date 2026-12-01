# AGENTS.md — The Daily Commonplace

Operational and architectural guide for AI coding agents working on **The Daily Commonplace** (`ghchinoy/daily-commonplace`).

## 1. Architecture Invariants

- **Zero external Go dependencies:** Keep `go.mod` strictly Go standard library (`net/http`, `encoding/xml`, `log/slog`, `html/template`, `go:embed`). Do not introduce third-party modules without explicit approval.
- **Dual-mode single binary:** Preserve both execution modes in `cmd/commonplace`:
  - `commonplace serve` — local HTTP preview server (`GET /`, `GET /text`, `GET /api/newsletter`, `POST /send`) with the browser-only sticky preview bar.
  - `commonplace job` — one-shot Google Cloud Run Job mode triggered by Cloud Scheduler.
- **Grounded URLs only:** Gemini synthesizes editorial prose into structured JSON (`subject`, `opening_note`, `sections`, `closing_note`), while Go preserves verified `SourceURL` and `ImageURL` fields verbatim from fetched `SourceItem` structs. Never let the model invent links. Keep the deterministic template fallback working when no Gemini credentials are configured.

## 2. Secret, PII & Public-Repo Hygiene

- **No hardcoded project IDs or PII:** Never hardcode personal GCP project IDs, personal email addresses, or credentials in `Makefile`, `deploy/*.sh`, tests, or docs. Scripts must read `GCP_PROJECT` from the environment or fall back to `gcloud config get-value project`.
- **Protect `.env` everywhere:** Never print `.env` secret values in commands or logs (`set +x` in deploy scripts). Keep `.env` and `.env.*` (except `.env.example`) excluded in `.gitignore`, `.dockerignore`, and `.gcloudignore`.
- **Cloud Run `.env` isolation:** `config.Load()` must skip reading `.env` whenever `CLOUD_RUN_JOB` or `K_SERVICE` is set.
- **Least-privilege Cloud Run IAM:** Sync secrets via `make sync-secrets` (`deploy/sync-secrets.sh`, in-memory SHA-256 comparison) and run the Cloud Run Job under a dedicated `daily-commonplace-job` service account with per-secret `roles/secretmanager.secretAccessor` bindings and scoped `roles/run.invoker` — never the default Compute Engine service account.

## 3. Vertex AI & Cloud Run Conventions

- **Prefer Vertex AI ADC on Cloud Run:** Default `GEMINI_AUTH=vertex` (`roles/aiplatform.user`) so Cloud Run requires no static `GEMINI_API_KEY` secret.
- **Decouple Vertex location from Cloud Run region:** Newer Gemini models (e.g., `gemini-4-hydrogen`) are served on Vertex AI's `global` endpoint (`https://aiplatform.googleapis.com/v1/projects/.../locations/global/...`, with no `global-` hostname prefix), separate from the job's compute region (`GCP_REGION`, e.g. `us-central1`).
- **Honor `.env` model selection:** `deploy/deploy-cloud-run-job.sh` reads non-secret `GEMINI_MODEL`, `EMAIL_TO`, and `EMAIL_FROM` from `.env` when not overridden in the shell rather than hardcoding older defaults.

## 4. Observability & External API Resilience

- **Cloud Logging severity:** In JSON log mode (`CLOUD_RUN_JOB` / `K_SERVICE`), map `slog`'s `level` attribute to `severity` (`WARN` → `WARNING`) so Cloud Logging displays native severity badges.
- **Actionable HTTP errors:** On non-200 responses from external APIs, log the status code, request parameters (e.g., `page`), key headers (`Server`, `CF-Ray`, `Content-Type`), and a truncated response body snippet so WAF blocks on cloud egress IPs are immediately distinguishable from API errors.
- **Graceful source fallbacks:**
  - **Art & Culture:** Respect Art Institute of Chicago's 1,000-result `/artworks/search` pagination cap (`page * limit <= 1000`), send `AIC-User-Agent`, and fall back to the Cleveland Museum of Art Open Access API (`openaccess-api.clevelandart.org`, CC0) on failure.
  - **Space & Science:** Enrich generic/logo responses or `HTTP 500` failures from `api.nasa.gov/planetary/apod` via NASA's official `https://science.nasa.gov/feed/apod-basic/` RSS feed, and prioritize `/cds/apod/` paths in HTML fallbacks.

## 5. Verification Before Commit

- **In-memory regression tests:** Every production API quirk or fallback fix must include a unit test using an in-memory `http.RoundTripper` (zero live network sockets in `go test`).
- **Pre-commit checks:** Run all of the following cleanly before committing:
  ```bash
  gofmt -s -w .
  go vet ./...
  go test -race ./...
  bash -n deploy/sync-secrets.sh deploy/deploy-cloud-run-job.sh
  ```

## 6. Iterative Elaboration Documentation

When fixing a live quirk or adding a capability, update both documents in the same commit so the repository remains a useful case study for readers:
- `CHANGELOG.md` — add a human-curated entry under `## [Unreleased]` following Keep a Changelog v1.1.0 and Common Changelog.
- `docs/debugging-journal.md` — record the symptom, root-cause diagnosis, and fix chronologically.
