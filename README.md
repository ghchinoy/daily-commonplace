# The Daily Commonplace

[![Built with Google Antigravity](https://img.shields.io/badge/Built_with-Google_Antigravity-4285F4?style=flat&logo=google&logoColor=white)](https://antigravity.google/)

A personal, Substack-styled daily newsletter written in pure Go (zero external dependencies) that runs both as a **local HTTP preview server** and as a **Google Cloud Run Job**.

> Built as a sample application for **GDG Northern Colorado's DevFest 2026: Build AI @ Aims** — read the companion write-up and slide deck links at [DevFest 2026 at Aims: Launching Portfolios with AI, Live Q&A, and a bonus Personal Newsletter](https://ghc.wtf/writing/devfest-2026-build-ai-at-aims/). Inspired by [Paige Bailey's personal daily newsletter](https://x.com/DynamicWebPaige/status/2123139847133208866).

Every issue curates three public-knowledge pillars into a warm, 3–5 minute essayistic morning read:

1. **Art & Culture** — [Art Institute of Chicago Public API](https://api.artic.edu/docs/) (date-seeded public-domain artworks with IIIF high-res imagery), with automatic fallback to the [Cleveland Museum of Art Open Access API](https://openaccess-api.clevelandart.org/) (CC0 public domain) when AIC is unavailable or blocks cloud egress IPs
2. **Space & Science** — [NASA Astronomy Picture of the Day (APOD)](https://science.nasa.gov/apod/) (with automatic fallback to NASA's official `apod-basic` RSS feed and page scraper)
3. **History & Curiosities** — [Wikimedia REST API](https://api.wikimedia.org/) (Wikipedia Featured Article + *On This Day* highlights)

## Prerequisites

- **Go 1.25+** (uses only the Go standard library; zero third-party modules)
- Optional for AI prose: a **Gemini API key** (local) or a **Google Cloud project** with Vertex AI enabled (Cloud Run)
- Optional for email delivery: **Gmail App Password** (SMTP) or a **Resend API key** (otherwise writes local HTML/TXT previews to `./out/`)

## Quick Start

```bash
cp .env.example .env

# Run unit tests
make test

# Start the local HTTP preview server (http://localhost:8080)
make serve

# Or run one-shot job mode locally (writes HTML + TXT preview to ./out/)
make job-dryrun
```

`commonplace` automatically loads `.env` during local runs (without overriding exported shell variables) and skips `.env` when running on Cloud Run (`CLOUD_RUN_JOB` or `K_SERVICE`).

## HTTP Server Endpoints (`commonplace serve`)

| Method & Path | Description |
| --- | --- |
| `GET /` | Substack-styled HTML newsletter preview with sticky browser-only toolbar (`?date=YYYY-MM-DD&refresh=true`) |
| `GET /text` | Plain-text multipart preview |
| `GET /api/newsletter` | Full generated `Edition` as JSON (`?date=&refresh=`) |
| `GET /api/sources/{pillar}` | Query a single raw source directly (`art`, `space`, or `history`) |
| `POST /send` | Generate and send the newsletter (optional `Authorization: Bearer $SEND_AUTH_TOKEN`, body `{"date":"...","to":"...","refresh":false}`) |
| `GET /healthz` | Health & configuration status |

## Editorial Writing (Gemini + Graceful Fallback)

- **Local (`GEMINI_API_KEY`)**: Set `GEMINI_API_KEY` from Google AI Studio and choose a model via `GEMINI_MODEL` (e.g., `gemini-2.5-flash` or `gemini-4-hydrogen`).
- **Cloud Run (`Vertex AI ADC`)**: Set `GOOGLE_CLOUD_PROJECT` and `GOOGLE_CLOUD_LOCATION` (`global` for newer Gemini models) to authenticate with Workload Identity — no static Gemini API key required.
- **Zero-config fallback**: If no Gemini credentials are set, `commonplace` falls back to a clean deterministic editorial template so local previews always work out of the box.

## Email Delivery (`MAILER_PROVIDER`)

- `auto` *(default)*: uses **Resend** if `RESEND_API_KEY` is set, else **SMTP** (e.g., Gmail App Password) if `SMTP_USERNAME` + `SMTP_PASSWORD` are set, else **dry-run** (writes HTML/TXT files to `./out/`).
- Override explicitly with `MAILER_PROVIDER=smtp|resend|dryrun`.

## Deploying as a Cloud Run Job + Daily Scheduler

Deployment uses a dedicated least-privilege service account (`daily-commonplace-job@<project>.iam.gserviceaccount.com`) with per-secret Secret Manager bindings, Vertex AI ADC (zero static Gemini API key), and `.dockerignore` / `.gcloudignore` isolation so `.env` is never uploaded or baked into container layers.

1. Fill in `.env` with `EMAIL_TO`, `NASA_API_KEY`, and your mailer credentials (`SMTP_USERNAME` + `SMTP_PASSWORD` for Gmail SMTP, or `RESEND_API_KEY` for Resend).
2. Idempotently sync only your secret values into Google Secret Manager (values are hashed in memory and never echoed):
   ```bash
   GCP_PROJECT=your-gcp-project make sync-secrets
   ```
3. Build the distroless container via Cloud Build, deploy the Cloud Run Job, and configure the daily Cloud Scheduler trigger (default: `0 7 * * *` `America/Denver`, Gmail SMTP + Vertex AI ADC):
   ```bash
   GCP_PROJECT=your-gcp-project make deploy-job
   ```
   *(Override defaults as needed, e.g. `MAILER_PROVIDER=resend`, `GEMINI_AUTH=api-key`, `TIMEZONE=America/New_York`, `GCP_REGION=us-central1`.)*
4. Trigger an on-demand test execution:
   ```bash
   GCP_PROJECT=your-gcp-project make run-job
   ```

## Further Reading

- [How We Created a Personal Newsletter with Antigravity](docs/how-we-created-a-personal-newsletter-with-antigravity.md)
- [Debugging Journal](docs/debugging-journal.md) — chronological log of live API quirks and production fixes
- [CHANGELOG.md](CHANGELOG.md)
- [DevFest 2026 at Aims blog post](https://ghc.wtf/writing/devfest-2026-build-ai-at-aims/)

## Make It Your Own

*The Daily Commonplace* is designed to be forked and remixed—zero third-party Go dependencies, clean `Source` / `Writer` / `Mailer` interfaces, and a tokenized, WCAG-tested template. A few ways to tailor it to your own morning ritual:

- **Swap or add daily pillars** — Implement `sources.Source` to pull in poetry, Smithsonian/Met CC0 artworks, arXiv papers, local sky/weather, or your favorite RSS feeds.
- **Build a "Pillar Scout" Agent Skill** — Author a `SKILL.md` that researches candidate public APIs (checking licensing, pagination caps, and fallback feeds) and scaffolds the stdlib Go source and in-memory `http.RoundTripper` tests automatically.
- **Add a read-aloud morning micro-podcast** — Narrate each issue with [Gemini Text-to-Speech](https://docs.cloud.google.com/gemini/platform/models/text-to-speech) and score gentle intro/outro bumpers with **Lyria** (see the [GenMedia MCP skills](https://github.com/GoogleCloudPlatform/genmedia-creative-studio/tree/main/experiments/mcp-genmedia/skills) such as `genmedia-voice-director` and `genmedia-audio-engineer` for expressive prompting and mixing patterns).
- **Customize the voice & palette** — Tune `systemPrompt` in `internal/editorial/writer.go` for any persona or language, and re-theme `render.DefaultPalette()` with `TestDefaultPalette_WCAGContrast` guarding WCAG 2.2 AA readability.
- **Deliver anywhere** — Implement `mailer.Mailer` to publish a private RSS feed, post to Slack/Discord, send to an e-ink reader, or archive daily JSON editions.

See **[Extending The Daily Commonplace](docs/extending-the-commonplace.md)** for file-by-file checklists, open API ideas, and the Gemini TTS + Lyria audio pipeline sketch.
