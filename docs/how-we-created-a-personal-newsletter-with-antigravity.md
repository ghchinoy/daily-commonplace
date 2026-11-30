# How We Created a Personal Newsletter with Antigravity

*From a single prompt to a Substack-styled, zero-dependency Go newsletter running locally and on Google Cloud Run Jobs.*

---

Most of us subscribe to more newsletters than we can ever read. Inspired by [Paige Bailey's personal daily newsletter](https://x.com/DynamicWebPaige/status/2123139847133208866), what if instead of sifting through a crowded inbox, you built **one** personal daily edition—curated exclusively around your own learning goals, written in the voice of your favorite essayists, and delivered to your inbox every morning before coffee?

In this post, we'll walk through how we designed, built, debugged, and deployed **The Daily Commonplace** using **Antigravity**—turning a rough idea into a production-ready Go server and Cloud Run Job in a single working session.

---

## 1. Starting with `/grill-me`: Designing Before Coding

When building with an AI coding agent, it is tempting to say *"build me a newsletter"* and let it guess every architectural detail. Instead, we started with Antigravity's `/grill-me` command, which flips the script: the agent interviews *you* one decision at a time, walking down the design tree with recommended defaults until you share a complete spec.

In just eight quick questions, we nailed down every branch of the system:

| Design Branch | Decision |
| --- | --- |
| **3 Learning Pillars** | **Art & Culture** (Art Institute of Chicago), **Space & Science** (NASA APOD), **History & Curiosities** (Wikipedia Featured Article + *On This Day*) |
| **Editorial Engine** | Gemini REST synthesis (supporting both `GEMINI_API_KEY` and Vertex AI ADC) with a graceful template fallback |
| **Editorial Voice** | Warm, curious essayist (*The Marginalian* / *Austin Kleon* style), 3–5 min read with a thematic intro connecting all three pieces |
| **Binary Architecture** | Single Go binary with two modes: `serve` (local/HTTP preview & JSON API) and `job` (one-shot Cloud Run Job) |
| **State & Deduplication** | Stateless & deterministic by date (date-seeded artwork selection + date-keyed NASA/Wikipedia feeds) + in-memory cache in `serve` mode |
| **Email Delivery** | Pluggable `Mailer` interface: Resend API, Gmail SMTP (App Password), or local dry-run files |
| **Deployment** | Multi-stage distroless `Dockerfile` + Cloud Run Job + daily Cloud Scheduler + Secret Manager |
| **Identity** | *The Daily Commonplace* (configurable via `NEWSLETTER_TITLE`) |

Because every trade-off was resolved up front, there was zero wasted rework when the code was generated.

Here is the exact opening prompt that kicked off the `/grill-me` session:

> `/grill-me` I'd like to create a personal newsletter that sends me daily updates about interesting items and topics, it should be styled and written well, like a popular Substack newsletter. I want 3 personal options using interesting public sources, that further my learning goals - such as the Art Institute of Chicago for cultural info. It can start out as a Go server to query, but we should also be able to be a cloud run job, if we want to deploy it, and then send it to my email.

---

## 2. Architecture: Pure Go, Zero External Dependencies

One of the nicest surprises of the build was keeping the entire application in **pure Go standard library**—zero third-party dependencies in `go.mod`:

- **Concurrent Source Fetching**: All three public APIs are queried in parallel via goroutines and assembled in canonical pillar order.
- **Deterministic Art Selection**: Since the Art Institute of Chicago API doesn't have an "artwork of the day" endpoint, we hash `YYYY-MM-DD` to deterministically pick a public-domain work with a high-resolution IIIF image—meaning `?date=2026-11-20` is reproducible and never needs a database.
- **Grounded Editorial Prose**: Gemini receives the verified source JSON and returns structured JSON (`subject`, `opening_note`, `sections`, `takeaway`, `closing_note`), while all URLs and image links are strictly preserved from the original `SourceItem` structs so links can never be hallucinated.
- **Email-Safe Substack Styling**: Templates are embedded directly into the binary (`go:embed`) using a 620px table-based layout, inline CSS, Georgia serif typography, terracotta eyebrows, and a multipart plain-text fallback.

```mermaid
flowchart LR
    subgraph Sources["Public Knowledge Sources"]
        AIC["Art Institute of Chicago\n(IIIF Public Domain)"]
        NASA["NASA APOD\n(Image / Video + Page Fallback)"]
        WIKI["Wikimedia REST API\n(Featured + On This Day)"]
    end

    subgraph Core["Go Binary (commonplace)"]
        REG["Concurrent Registry"]
        WRITER["Gemini Editorial Writer\n(+ Template Fallback)"]
        RENDER["Substack HTML + Text\nRenderer (go:embed)"]
    end

    subgraph Delivery["Dual Execution Modes"]
        SERVE["serve: HTTP Preview\n+ 'Send to my inbox' Bar"]
        JOB["job: Cloud Run Job\n+ Cloud Scheduler"]
        MAIL["Mailer: Resend / Gmail SMTP / Dry-Run"]
    end

    AIC & NASA & WIKI --> REG --> WRITER --> RENDER
    RENDER --> SERVE
    RENDER --> JOB
    SERVE -->|POST /send| MAIL
    JOB --> MAIL
```

---

## 3. Real-World Iteration: Where Agentic Pairing Shines

The first build compiled cleanly and passed all unit tests—and then we ran it live against the real internet. That's where the most interesting engineering moments happened:

1. **Verifying `.env` safely & adding auto-loading**: After setting up `.env` with NASA, Gemini, and Gmail SMTP credentials, Antigravity audited the config without printing secrets, caught that `EMAIL_TO` still held a placeholder, and added zero-dependency `.env` auto-loading right into `internal/config`.
2. **Human-readable local logs vs. Cloud Run JSON**: Structured JSON logs are great for Cloud Logging, but noisy in a local terminal. We switched the logger to auto-detect Cloud Run (`K_SERVICE` / `CLOUD_RUN_JOB`) and default to clean `slog.TextHandler` locally—printing every fetched source, image URL, and Gemini latency.
3. **Hotlink protection on Art Institute of Chicago images**: Loading `www.artic.edu/iiif/2/...` from `http://localhost:8080` tripped Referer-based blocking. Adding `referrerpolicy="no-referrer"` to the rendered `<img>` tags resolved it cleanly for both local preview and browser viewing.
4. **The NASA APOD logo bug**: NASA's legacy `api.nasa.gov/planetary/apod` endpoint occasionally returns a default NASA logo asset instead of the daily astronomy photo. Because the logo URL still ends in `.png`, a naive file-extension check lets it slip through. We added placeholder detection and a fallback scraper that extracts the actual daily image directly from the referred `apod.nasa.gov/apod/apYYMMDD.html` page—along with a unit test to lock in the fix.
5. **One-click "Send to my inbox" preview bar**: To bridge previewing and sending, we injected a sticky dark preview bar *only* on `GET /`—complete with model/mailer badges, a date picker, a **Regenerate** button, and a **Send to my inbox** button backed by `POST /send`. The actual HTML sent to your email client remains 100% pure email markup.

---

## 4. From Laptop to Daily Cloud Run Job

When you're ready to put *The Daily Commonplace* on autopilot, the exact same binary ships in a ~10 MB distroless container (`Dockerfile`) with `CMD ["job"]`:

- **Local preview**: `make serve` -> open `http://localhost:8080`
- **One-shot local dry-run**: `make job-dryrun` -> writes HTML + TXT previews to `./out/`
- **Production daily delivery**: `GCP_PROJECT=your-project EMAIL_TO=you@example.com make deploy-job` builds via Cloud Build, wires Secret Manager (`GEMINI_API_KEY`, `RESEND_API_KEY`, `NASA_API_KEY`), deploys the Cloud Run Job, and schedules a 7:00 AM daily trigger via Cloud Scheduler.

---

## 5. Key Takeaways

- **Interview before you implement**: Spending two minutes in `/grill-me` eliminated guesswork and produced a cohesive architecture on the first pass.
- **Design for dual modes early**: A single binary that runs as both an HTTP preview server and a Cloud Run Job makes local iteration effortless and cloud deployment trivial.
- **Test against live quirks**: Real public APIs have hotlink rules, video days, and occasional logo fallbacks. Fast local logs + an interactive preview bar make spotting and fixing those quirks painless.

---

## Appendix: Potential Presentation Slide Deck Outline

*Target length: 20–25 minutes (conference talk / DevFest session) with a 3-minute live demo.*

### Slide 1 — Title Slide
- **Title**: *Building a Personal Substack-Style Newsletter with Antigravity*
- **Subtitle**: From Idea to Go Server & Cloud Run Job in One Session
- **Visual**: Clean masthead mockup of *The Daily Commonplace*

### Slide 2 — The Problem: Inbox Noise vs. Intentional Learning
- We subscribe to dozens of newsletters, skim 10%, and archive the rest.
- **The Idea**: One 4-minute daily commonplace book built around *your* learning goals using free public cultural & scientific APIs.

### Slide 3 — Step 1: Don't Prompt-and-Pray — Use `/grill-me`
- How `/grill-me` walks the design tree one question at a time.
- Show the 8 decisions resolved in under 2 minutes (sources, editorial voice, dual-mode binary, stateless selection, mailer, deployment).
- **Takeaway**: Better upfront alignment = cleaner first-draft code.

### Slide 4 — The Three Public Knowledge Pillars
- **Art & Culture**: Art Institute of Chicago API (public-domain works + IIIF high-res imagery, date-seeded).
- **Space & Science**: NASA APOD API (cosmos imagery + video handling).
- **History & Curiosities**: Wikimedia REST API (Featured Article + *On This Day*).
- **Key insight**: Stateless, date-deterministic selection means zero database overhead.

### Slide 5 — Turning Raw API JSON into Substack-Quality Prose
- Feeding verified `SourceItem` JSON into Gemini with a specific editorial persona (*The Marginalian* / *Austin Kleon*).
- Structured JSON output (`subject`, `opening_note`, `sections`, `takeaway`, `closing_note`).
- **Guardrail**: Never let the LLM invent links—preserve verified `SourceURL` and `ImageURL` fields in Go + keep a deterministic template fallback.

### Slide 6 — System Architecture (Pure Go, Zero Dependencies)
- Embed the Mermaid flow diagram (`Sources -> Concurrent Registry -> Gemini Writer -> HTML/Text Renderer -> serve | job -> Mailer`).
- Why zero external dependencies in `go.mod` shines: fast offline tests, instant builds, tiny distroless container.

### Slide 7 — Crafting Email-Safe Substack HTML
- Why email HTML is its own world (table layout, inline CSS, 620px column, Georgia serif, multipart plain-text fallback).
- Embedding templates with `go:embed` for a single self-contained binary.

### Slide 8 — Live Demo: Local Preview & "Send to My Inbox"
- Start `make serve`, open `http://localhost:8080`.
- Walk through the sticky browser-only preview bar: model/mailer badges, date picker, **Regenerate**, and one-click **Send to my inbox**.
- Show the clean email arriving in Gmail (without the preview bar!).

### Slide 9 — Real-World Debugging with an Agent
- Three live bugs we hit and fixed in minutes:
  1. `.env` auto-loading + safe secret verification.
  2. Art Institute of Chicago hotlink blocking (`referrerpolicy="no-referrer"`).
  3. NASA APOD returning the default NASA logo -> placeholder detection + APOD page image extraction + regression test.

### Slide 10 — Dual-Mode Cloud Deployment (Cloud Run Job + Scheduler)
- Same binary, two commands: `commonplace serve` vs. `commonplace job`.
- Multi-stage distroless `Dockerfile` -> Cloud Build -> Cloud Run Job -> Secret Manager -> Cloud Scheduler (`0 7 * * *`).
- Zero idle server cost: runs once a morning for a few seconds and exits.

### Slide 11 — Testing & Observability
- In-memory `http.RoundTripper` mocks (14 fast, race-checked unit tests with zero network sockets).
- Environment-aware logging: readable `slog.TextHandler` locally, structured JSON automatically on Cloud Run.

### Slide 12 — Wrap-Up & Try It Yourself
- 3 patterns to steal for your next project:
  1. Start complex builds with `/grill-me`.
  2. Build dual-mode binaries (`serve` for humans, `job` for cron).
  3. Keep LLM outputs structured and ground every URL in verified API data.
- **CTA**: Repo link, `.env.example`, and ideas for swapping in your own 3 learning pillars (arXiv, Open Library, Met Museum, Hacker News, etc.).
