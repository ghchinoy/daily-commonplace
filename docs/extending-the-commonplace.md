# Extending *The Daily Commonplace*

*Practical blueprints for forking, tailoring, and remixing your own personal daily briefing.*

---

**The Daily Commonplace** was built with zero third-party Go dependencies and three small, decoupled interfaces—[`sources.Source`](../internal/sources/source.go), [`editorial.Writer`](../internal/editorial/writer.go), and [`mailer.Mailer`](../internal/mailer/mailer.go)—plus a tokenized [`render.Palette`](../internal/render/renderer.go). That makes it straightforward to bend the app around your own curiosity, voice, and morning routine without fighting a framework.

Below are five ways to make it your own, from swapping a single data source to turning every morning's issue into a scored micro-podcast.

---

## 1. Swap or Add Daily Pillars

Each daily theme in an issue is a **pillar** (`model.Pillar`). Out of the box, the app ships with three: `art` (Art Institute of Chicago / Cleveland Museum of Art), `space` (NASA APOD), and `history` (Wikipedia Featured Article & *On This Day*).

### Four-file checklist to add a new pillar

1. **Declare the pillar constant** in [`internal/model/model.go`](../internal/model/model.go):
   ```go
   const (
       PillarArt        Pillar = "art"
       PillarSpace      Pillar = "space"
       PillarHistory    Pillar = "history"
       PillarLiterature Pillar = "literature" // new
   )
   ```
2. **Implement `sources.Source`** in a new file (e.g., `internal/sources/poetry.go`):
   ```go
   type Source interface {
       Pillar() model.Pillar
       Fetch(ctx context.Context, date time.Time) (model.SourceItem, error)
   }
   ```
   - Keep fetching deterministic by `date` (hash `date.Format("2006-01-02")` if the API doesn't have a "today" endpoint) so `?date=YYYY-MM-DD` stays reproducible without a database.
   - Return verified `SourceURL` and `ImageURL` values in `model.SourceItem`—`EditorialWriter.assembleEdition` copies those fields verbatim so Gemini never hallucinates links.
   - Add an in-memory `http.RoundTripper` test in [`internal/sources/sources_test.go`](../internal/sources/sources_test.go) so `go test -race ./...` makes zero live network calls.
3. **Register the source** in `NewRegistry` inside [`internal/sources/source.go`](../internal/sources/source.go) (which automatically fetches it concurrently in `FetchAll` and exposes `GET /api/sources/{pillar}`).
4. **Update the editorial prompt and fallback** in [`internal/editorial/writer.go`](../internal/editorial/writer.go):
   - Mention the new pillar in `systemPrompt` and `buildEditorialPrompt`'s JSON schema example.
   - Add its Roman-numeral eyebrow prefix to `fallbackSectionDraft`.

### Open, zero-or-low-friction APIs to try

| Pillar Idea | Candidate Public Source | Why It Works Well |
| --- | --- | --- |
| **Poetry & Literature** | [PoetryDB](https://poetrydb.org/) or [Project Gutenberg / Gutendex](https://gutendex.com/) | No API key required; date-seeded poem or short public-domain excerpt |
| **Museums & Design** | [Smithsonian Open Access](https://www.si.edu/openaccess/devtools) or [The Met Collection API](https://metmuseum.github.io/) | Millions of CC0 objects with high-res imagery |
| **Essays & Visual History** | [The Public Domain Review RSS](https://publicdomainreview.org/rss.xml) | Rich illustrated essays; stdlib `encoding/xml` parses RSS natively |
| **Research Papers** | [arXiv API](https://info.arxiv.org/help/api/index.html) | Atom XML feed filterable by category (`cs.AI`, `astro-ph`, `q-bio`) |
| **Local Sky & Weather** | [Open-Meteo](https://open-meteo.com/) | No API key; sunrise/sunset, golden hour, or local forecast blurb |
| **Music & Recordings** | [Library of Congress National Jukebox / Chronicling America](https://libraryofcongress.github.io/data-exploration/) | Historical recordings and newspaper front pages from "this day in history" |

> **Tip from production:** Public APIs sometimes behave differently from cloud egress IPs than from your laptop (e.g., WAF challenges or undocumented pagination limits). See the [Debugging Journal](debugging-journal.md) for the diagnostic-logging and graceful-fallback patterns used by Art Institute of Chicago and NASA APOD.

---

## 2. Create an Agent Skill to Research & Scaffold New Pillars

Instead of manually hunting for API docs and writing boilerplate parsers, you can author a reusable **Agent Skill** (a `SKILL.md` for Antigravity or another coding agent) that acts as a **Pillar Scout**:

1. **Interview for curiosity themes:** Ask what topics you want to learn over the next quarter (e.g., Japanese woodblock prints, typography, botany, classical music, systems papers).
2. **Audit candidate public APIs before writing code:**
   - Check auth requirements (prefer keyless or single env-var keys), rate limits, license/CC0 status for images, and whether pagination has hard caps.
   - Verify whether an RSS/Atom fallback exists in case the primary JSON API goes down.
3. **Generate stdlib-only Go + tests automatically:**
   - Scaffold `internal/sources/<pillar>.go` using only Go's standard library (`net/http`, `encoding/json`, `encoding/xml`).
   - Generate in-memory `http.RoundTripper` regression tests covering happy paths, missing imagery, and non-200 fallback behavior.
   - Wire `model.Pillar`, `NewRegistry`, `buildEditorialPrompt`, and `CHANGELOG.md`, then run `go vet ./... && go test -race ./...`.

Pairing a Pillar Scout skill with [`AGENTS.md`](../AGENTS.md) lets your agent evolve your newsletter safely while preserving every architectural invariant (zero external deps, grounded URLs, no PII).

---

## 3. Turn Each Issue into a Read-Aloud Micro-Podcast (Gemini TTS + Lyria)

If you'd rather *listen* to your morning commonplace while making coffee or walking the dog, the structured `model.Edition` JSON returned by `GET /api/newsletter` (and built inside `commonplace job`) is an ideal input for a 3–5 minute audio edition.

### Suggested audio pipeline

```text
model.Edition (Opening + 3 Sections + Closing)
        │
        ├─► 1. Script pass (Gemini)
        │      Adapt the essay into a conversational solo host read
        │      (or two-host back-and-forth) with natural transitions
        │
        ├─► 2. Expressive narration (Gemini TTS)
        │      Direct persona, scene, pacing, and inline audio tags
        │      → voice.wav
        │
        ├─► 3. Intro / transition / outro stings (Lyria)
        │      Compose a warm 6–10s acoustic theme (e.g., gentle felt piano
        │      or acoustic guitar) that matches the morning ritual
        │      → intro.wav, outro.wav
        │
        └─► 4. Mix & publish (ffmpeg + GCS / private RSS)
               Duck music (-12 dB), add smooth fades, encode MP3,
               upload to Cloud Storage, and link "Listen to today's issue"
               in the newsletter masthead (or serve a private podcast RSS feed)
```

### Inspiration & official references

- **[Gemini Text-to-Speech documentation](https://docs.cloud.google.com/gemini/platform/models/text-to-speech):** Covers controllable Gemini TTS models, available voices, and style-directed speech generation where the model responds to natural-language direction—not just what to say, but *how* to say it.
- **[GenMedia Creative Studio MCP Skills](https://github.com/GoogleCloudPlatform/genmedia-creative-studio/tree/main/experiments/mcp-genmedia/skills):** Ready-to-study Agent Skills demonstrating multi-step audio production with Google's GenMedia tools:
  - **`genmedia-voice-director`** — Uses a structured four-part prompting framework (**Audio Profile**, **The Scene**, **Director's Notes**, and **Transcript with inline audio tags**) to direct expressive Gemini TTS performances.
  - **`genmedia-audio-engineer`** — Shows how to pair **Gemini TTS** narration with **Lyria** soundtrack/bumper generation, volume ducking (`+6 dB` voice / `-12 dB` bed), fade-ins/fade-outs, and `ffmpeg` MP3 mastering.
  - **`genmedia-producer`** — Orchestrates end-to-end podcast creation and assembly workflows across those media tools.
- **[Lyria Prompt Guide](https://deepmind.google/models/lyria/prompt-guide/):** Practical guidance on genre, instrumentation, tempo, and dynamics for generating clean instrumental intro/outro bumpers.

You can prototype the audio workflow interactively from your editor using those MCP skills first, and once you love the sound, automate it as an optional post-render step in `commonplace job` (or a sibling Cloud Run Job triggered right after the newsletter runs).

---

## 4. Tailor the Editorial Voice & WCAG-Verified Visual Palette

- **Editorial voice:** Edit `systemPrompt` and `buildEditorialPrompt` in [`internal/editorial/writer.go`](../internal/editorial/writer.go). For example, switch from a warm *Marginalian*-style essayist to a crisp *Morning Brew* executive brief, a bilingual language-learning edition (essay in Spanish/French with vocabulary notes), or a kid-friendly dinner-table curiosity sheet.
- **Visual theme with automatic contrast guardrails:** All HTML email colors live in `render.DefaultPalette()` inside [`internal/render/renderer.go`](../internal/render/renderer.go). Change the accent, paper surface, or ink tokens to match your own aesthetic, then run:
  ```bash
  go test -v ./internal/render -run TestDefaultPalette_WCAGContrast
  ```
  The built-in zero-dependency WCAG 2.2 relative-luminance test verifies every foreground/background text pair meets the 4.5:1 AA threshold before you ever send an email.

---

## 5. Add New Delivery Channels or a Searchable Archive

Email delivery is isolated behind a two-method interface in [`internal/mailer/mailer.go`](../internal/mailer/mailer.go):

```go
type Mailer interface {
    Name() string
    Send(ctx context.Context, msg Message) (Receipt, error)
}
```

That makes it easy to swap or fan out delivery without touching source fetching or editorial synthesis:
- **Private RSS / Atom feed:** Write each day's `Edition` as an XML entry to a Cloud Storage bucket or GitHub Pages repo and read it in NetNewsWire, Feedbin, or Readwise Reader.
- **Chat webhooks:** Post a compact morning summary (plus featured artwork image) to a personal Slack, Discord, or Telegram channel using `net/http`.
- **E-ink / distraction-free reading:** Send the HTML/plain-text issue to a Kindle email address or render a print-friendly PDF for an e-ink tablet.
- **Personal commonplace archive:** Persist each day's `model.Edition` JSON to Cloud Storage or SQLite so you can search past discoveries and surface "one year ago in your commonplace" callbacks.
