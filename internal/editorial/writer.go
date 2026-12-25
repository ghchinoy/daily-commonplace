// Package editorial synthesizes Substack-styled newsletter editions from raw
// source items using Gemini (AI Studio API key or Vertex AI ADC) with a
// deterministic template fallback.
package editorial

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"math"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

const (
	defaultGeminiBaseURL       = "https://generativelanguage.googleapis.com/v1beta"
	metadataTokenURL           = "http://metadata.google.internal/computeMetadata/v1/instance/service-accounts/default/token"
	metadataTokenTimeout       = 3 * time.Second
	metadataTokenRefreshBuffer = 60 * time.Second
)

// Writer transforms raw SourceItems into a polished, Substack-style Edition.
type Writer interface {
	Compose(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error)
}

// EditorialWriter uses Gemini (API key or Vertex AI ADC) when configured,
// and gracefully falls back to a deterministic essay template otherwise.
type EditorialWriter struct {
	Config        config.Config
	Client        *http.Client
	GeminiBaseURL string
	Logger        *slog.Logger

	tokenMu         sync.Mutex
	cachedToken     string
	tokenExpiry     time.Time
	now             func() time.Time
	metadataTimeout time.Duration
}

// NewWriter creates an EditorialWriter from the application config.
func NewWriter(cfg config.Config, client *http.Client, logger *slog.Logger) *EditorialWriter {
	if client == nil {
		client = &http.Client{Timeout: 45 * time.Second}
	}
	if logger == nil {
		logger = slog.Default()
	}
	return &EditorialWriter{
		Config:          cfg,
		Client:          client,
		GeminiBaseURL:   defaultGeminiBaseURL,
		Logger:          logger,
		now:             time.Now,
		metadataTimeout: metadataTokenTimeout,
	}
}

type geminiDraft struct {
	Subject      string               `json:"subject"`
	PreviewText  string               `json:"preview_text"`
	OpeningTitle string               `json:"opening_title"`
	OpeningNote  []string             `json:"opening_note"`
	Sections     []geminiDraftSection `json:"sections"`
	ClosingNote  string               `json:"closing_note"`
}

type promptSourceItem struct {
	Pillar     model.Pillar `json:"pillar"`
	SourceName string       `json:"source_name"`
	Title      string       `json:"title"`
	Subtitle   string       `json:"subtitle,omitempty"`
	Creator    string       `json:"creator,omitempty"`
	Year       string       `json:"year,omitempty"`
	Summary    string       `json:"summary"`
	Highlights []string     `json:"highlights,omitempty"`
}

type geminiDraftSection struct {
	Pillar         string   `json:"pillar"`
	Eyebrow        string   `json:"eyebrow"`
	Headline       string   `json:"headline"`
	Kicker         string   `json:"kicker"`
	BodyParagraphs []string `json:"body_paragraphs"`
	Takeaway       string   `json:"takeaway"`
	GoDeeperLabel  string   `json:"go_deeper_label"`
}

// Compose builds a complete newsletter Edition from the fetched SourceItems.
func (w *EditorialWriter) Compose(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
	if len(items) == 0 {
		return model.Edition{}, fmt.Errorf("cannot compose edition with zero source items")
	}

	// Try Gemini if either GEMINI_API_KEY or GOOGLE_CLOUD_PROJECT is configured.
	if w.Config.GeminiAPIKey != "" || w.Config.GoogleCloudProject != "" {
		draft, provider, err := w.generateWithGemini(ctx, date, items)
		if err == nil {
			edition := w.assembleEdition(date, items, draft, provider)
			return edition, nil
		}
		w.Logger.Warn("gemini editorial synthesis failed; falling back to template",
			"error", err,
		)
	}

	draft := buildFallbackDraft(date, items)
	return w.assembleEdition(date, items, draft, "template-fallback"), nil
}

func (w *EditorialWriter) generateWithGemini(ctx context.Context, date time.Time, items []model.SourceItem) (geminiDraft, string, error) {
	prompt, err := buildEditorialPrompt(w.Config.NewsletterTitle, date, items)
	if err != nil {
		return geminiDraft{}, "", err
	}

	reqBody := map[string]any{
		"systemInstruction": map[string]any{
			"parts": []map[string]string{
				{"text": systemPrompt},
			},
		},
		"contents": []map[string]any{
			{
				"role": "user",
				"parts": []map[string]string{
					{"text": prompt},
				},
			},
		},
		"generationConfig": map[string]any{
			"temperature":      0.8,
			"responseMimeType": "application/json",
		},
	}

	encoded, err := json.Marshal(reqBody)
	if err != nil {
		return geminiDraft{}, "", fmt.Errorf("marshal gemini request: %w", err)
	}

	endpoint, headerName, headerVal, provider, err := w.resolveGeminiEndpoint(ctx)
	if err != nil {
		return geminiDraft{}, "", err
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, endpoint, bytes.NewReader(encoded))
	if err != nil {
		return geminiDraft{}, "", err
	}
	req.Header.Set("Content-Type", "application/json")
	if headerName != "" && headerVal != "" {
		req.Header.Set(headerName, headerVal)
	}

	resp, err := w.Client.Do(req)
	if err != nil {
		return geminiDraft{}, "", fmt.Errorf("gemini request: %w", redactURLError(err))
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	respBytes, err := io.ReadAll(io.LimitReader(resp.Body, 2<<20))
	if err != nil {
		return geminiDraft{}, "", fmt.Errorf("read gemini response: %w", err)
	}
	if resp.StatusCode != http.StatusOK {
		return geminiDraft{}, "", fmt.Errorf("gemini returned status %d: %s", resp.StatusCode, truncate(string(respBytes), 300))
	}

	draft, err := parseGeminiResponse(respBytes)
	if err != nil {
		return geminiDraft{}, "", err
	}
	return draft, provider, nil
}

func (w *EditorialWriter) resolveGeminiEndpoint(ctx context.Context) (endpoint, headerName, headerVal, provider string, err error) {
	if w.Config.GeminiAPIKey != "" {
		base := w.GeminiBaseURL
		if base == "" {
			base = defaultGeminiBaseURL
		}
		endpoint = fmt.Sprintf("%s/models/%s:generateContent",
			strings.TrimRight(base, "/"), w.Config.GeminiModel)
		return endpoint, "x-goog-api-key", w.Config.GeminiAPIKey, "gemini-api:" + w.Config.GeminiModel, nil
	}

	token, err := w.fetchGCPMetadataToken(ctx)
	if err != nil {
		return "", "", "", "", fmt.Errorf("vertex ai metadata token: %w", err)
	}
	loc := strings.TrimSpace(w.Config.GoogleCloudLocation)
	if loc == "" {
		loc = "global"
	}
	host := fmt.Sprintf("%s-aiplatform.googleapis.com", loc)
	if strings.EqualFold(loc, "global") {
		host = "aiplatform.googleapis.com"
	}
	endpoint = fmt.Sprintf("https://%s/v1/projects/%s/locations/%s/publishers/google/models/%s:generateContent",
		host, w.Config.GoogleCloudProject, loc, w.Config.GeminiModel)
	return endpoint, "Authorization", "Bearer " + token, "vertex-ai:" + w.Config.GeminiModel, nil
}

func redactURLError(err error) error {
	var urlErr *url.Error
	if !errors.As(err, &urlErr) {
		return err
	}
	cleanURL := urlErr.URL
	if parsed, parseErr := url.Parse(urlErr.URL); parseErr == nil {
		parsed.RawQuery = ""
		parsed.Fragment = ""
		parsed.User = nil
		cleanURL = parsed.String()
	}
	return &url.Error{
		Op:  urlErr.Op,
		URL: cleanURL,
		Err: urlErr.Err,
	}
}

func (w *EditorialWriter) currentTime() time.Time {
	if w.now != nil {
		return w.now()
	}
	return time.Now()
}

func (w *EditorialWriter) cachedMetadataToken(now time.Time) (string, bool) {
	w.tokenMu.Lock()
	defer w.tokenMu.Unlock()
	if w.cachedToken != "" && now.Before(w.tokenExpiry) {
		return w.cachedToken, true
	}
	return "", false
}

func (w *EditorialWriter) cacheMetadataToken(token string, expiresIn int, now time.Time) {
	ttl := time.Duration(expiresIn)*time.Second - metadataTokenRefreshBuffer
	if ttl <= 0 {
		return
	}
	w.tokenMu.Lock()
	w.cachedToken = token
	w.tokenExpiry = now.Add(ttl)
	w.tokenMu.Unlock()
}

func (w *EditorialWriter) metadataTokenTimeoutDuration() time.Duration {
	if w.metadataTimeout > 0 {
		return w.metadataTimeout
	}
	return metadataTokenTimeout
}

func (w *EditorialWriter) fetchGCPMetadataToken(ctx context.Context) (string, error) {
	now := w.currentTime()
	if token, ok := w.cachedMetadataToken(now); ok {
		return token, nil
	}

	metaCtx, cancel := context.WithTimeout(ctx, w.metadataTokenTimeoutDuration())
	defer cancel()

	req, err := http.NewRequestWithContext(metaCtx, http.MethodGet, metadataTokenURL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Metadata-Flavor", "Google")
	resp, err := w.Client.Do(req)
	if err != nil {
		return "", err
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("metadata server returned status %d", resp.StatusCode)
	}
	var payload struct {
		AccessToken string `json:"access_token"`
		ExpiresIn   int    `json:"expires_in"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return "", err
	}
	if payload.AccessToken == "" {
		return "", fmt.Errorf("empty access token from metadata server")
	}
	w.cacheMetadataToken(payload.AccessToken, payload.ExpiresIn, now)
	return payload.AccessToken, nil
}

func parseGeminiResponse(raw []byte) (geminiDraft, error) {
	var apiResp struct {
		Candidates []struct {
			Content struct {
				Parts []struct {
					Text string `json:"text"`
				} `json:"parts"`
			} `json:"content"`
		} `json:"candidates"`
	}
	if err := json.Unmarshal(raw, &apiResp); err != nil {
		return geminiDraft{}, fmt.Errorf("unmarshal gemini envelope: %w", err)
	}
	if len(apiResp.Candidates) == 0 || len(apiResp.Candidates[0].Content.Parts) == 0 {
		return geminiDraft{}, fmt.Errorf("gemini response contained no candidate text")
	}

	text := strings.TrimSpace(apiResp.Candidates[0].Content.Parts[0].Text)
	text = strings.TrimPrefix(text, "```json")
	text = strings.TrimPrefix(text, "```")
	text = strings.TrimSuffix(text, "```")
	text = strings.TrimSpace(text)

	var draft geminiDraft
	if err := json.Unmarshal([]byte(text), &draft); err != nil {
		return geminiDraft{}, fmt.Errorf("unmarshal gemini draft json: %w", err)
	}
	if strings.TrimSpace(draft.Subject) == "" || len(draft.Sections) == 0 {
		return geminiDraft{}, fmt.Errorf("gemini draft missing required subject or sections")
	}
	return draft, nil
}

func (w *EditorialWriter) assembleEdition(date time.Time, items []model.SourceItem, draft geminiDraft, generatedBy string) model.Edition {
	draftByPillar := make(map[model.Pillar]geminiDraftSection, len(draft.Sections))
	for _, s := range draft.Sections {
		draftByPillar[model.Pillar(strings.ToLower(strings.TrimSpace(s.Pillar)))] = s
	}

	sections := make([]model.Section, 0, len(items))
	for _, item := range items {
		ds, ok := draftByPillar[item.Pillar]
		if !ok || len(ds.BodyParagraphs) == 0 {
			ds = fallbackSectionDraft(item)
		}

		eyebrow := strings.TrimSpace(ds.Eyebrow)
		if eyebrow == "" {
			eyebrow = strings.ToUpper(item.PillarLabel)
		}
		headline := strings.TrimSpace(ds.Headline)
		if headline == "" {
			headline = item.Title
		}
		goDeeper := strings.TrimSpace(ds.GoDeeperLabel)
		if goDeeper == "" {
			goDeeper = fmt.Sprintf("Explore at %s", item.SourceName)
		}

		sections = append(sections, model.Section{
			Pillar:            item.Pillar,
			Eyebrow:           eyebrow,
			Headline:          headline,
			Kicker:            strings.TrimSpace(ds.Kicker),
			BodyParagraphs:    cleanParagraphs(ds.BodyParagraphs),
			Takeaway:          strings.TrimSpace(ds.Takeaway),
			GoDeeperLabel:     goDeeper,
			GoDeeperURL:       item.SourceURL,
			ImageURL:          item.ImageURL,
			ImageAlt:          item.ImageAlt,
			ImageCaption:      item.ImageCaption,
			IsVideo:           item.IsVideo,
			VideoURL:          item.VideoURL,
			SourceAttribution: item.SourceName,
			Raw:               item,
		})
	}

	openingNote := cleanParagraphs(draft.OpeningNote)
	if len(openingNote) == 0 {
		openingNote = []string{"Three quiet wonders from art, the cosmos, and the long arc of history — gathered for your morning coffee."}
	}

	edition := model.Edition{
		Title:         w.Config.NewsletterTitle,
		Tagline:       w.Config.NewsletterTagline,
		IssueDate:     date.Format("2006-01-02"),
		FormattedDate: date.Format("Monday, January 2, 2006"),
		IssueNumber:   issueNumberForDate(date),
		Subject:       strings.TrimSpace(draft.Subject),
		PreviewText:   strings.TrimSpace(draft.PreviewText),
		OpeningTitle:  strings.TrimSpace(draft.OpeningTitle),
		OpeningNote:   openingNote,
		Sections:      sections,
		ClosingNote:   strings.TrimSpace(draft.ClosingNote),
		GeneratedBy:   generatedBy,
		GeneratedAt:   time.Now().UTC(),
	}
	edition.ReadTimeMin = estimateReadTime(edition)
	return edition
}

const systemPrompt = `You are the sole editor and essayist of a beloved personal Substack newsletter.
Your voice is warm, intellectually curious, literary yet unpretentious — in the spirit of Maria Popova (The Marginalian) and Austin Kleon.
You write a 3–5 minute daily reading ritual that connects three distinct curiosities:
1. Art & Culture (from the Art Institute of Chicago)
2. Space & Science (from NASA Astronomy Picture of the Day)
3. History & Curiosities (from Wikipedia's Featured Article & On This Day)

Guidelines:
- Find a genuine, subtle thematic thread connecting the three items for the opening note. Never force a cliché; notice something real about human perception, craft, time, scale, or curiosity.
- For each section, write 2–3 crisp, vivid paragraphs (around 110–160 words per section) that illuminate WHY the piece is fascinating, placing it in human and historical context.
- Stay strictly faithful to the provided facts. Do not invent dates, attributions, or quotes not supported by the source material.
- Avoid corporate buzzwords, clickbait, or excessive exclamation marks.
- Return ONLY valid JSON matching the exact schema requested.`

func buildEditorialPrompt(title string, date time.Time, items []model.SourceItem) (string, error) {
	promptItems := make([]promptSourceItem, len(items))
	for i, item := range items {
		promptItems[i] = promptSourceItem{
			Pillar:     item.Pillar,
			SourceName: item.SourceName,
			Title:      item.Title,
			Subtitle:   item.Subtitle,
			Creator:    item.Creator,
			Year:       item.Year,
			Summary:    item.Summary,
			Highlights: item.Highlights,
		}
	}
	rawJSON, err := json.Marshal(promptItems)
	if err != nil {
		return "", err
	}

	return fmt.Sprintf(`Compose today's issue of "%s" for %s.

Here are today's three verified source items:
%s

Return a JSON object with this exact structure:
{
  "subject": "An intriguing, literary email subject line (max 65 chars, no emojis)",
  "preview_text": "One-sentence inbox preview teaser (max 110 chars)",
  "opening_title": "Short poetic title for today's opening note (3-7 words)",
  "opening_note": ["Paragraph 1 weaving a thematic thread across all three items", "Optional short paragraph 2 inviting the reader in"],
  "sections": [
    {
      "pillar": "art",
      "eyebrow": "I. ART & CULTURE · ART INSTITUTE OF CHICAGO",
      "headline": "Engaging editorial headline for the artwork",
      "kicker": "Artist, year, and medium in one crisp line",
      "body_paragraphs": ["Paragraph 1...", "Paragraph 2..."],
      "takeaway": "One memorable sentence starting with a sharp insight ('Notice how...' or 'What stays with you...')",
      "go_deeper_label": "See the full work at the Art Institute of Chicago"
    },
    {
      "pillar": "space",
      "eyebrow": "II. SPACE & SCIENCE · NASA APOD",
      "headline": "...",
      "kicker": "...",
      "body_paragraphs": ["...", "..."],
      "takeaway": "...",
      "go_deeper_label": "View the high-resolution image on NASA APOD"
    },
    {
      "pillar": "history",
      "eyebrow": "III. HISTORY & CURIOSITIES · WIKIPEDIA",
      "headline": "...",
      "kicker": "...",
      "body_paragraphs": ["...", "..."],
      "takeaway": "...",
      "go_deeper_label": "Read the full featured article on Wikipedia"
    }
  ],
  "closing_note": "A warm 2-sentence sign-off leaving the reader with a lingering question or reflection for the day."
}`, title, date.Format("Monday, January 2, 2006"), string(rawJSON)), nil
}

func buildFallbackDraft(date time.Time, items []model.SourceItem) geminiDraft {
	titles := make([]string, 0, len(items))
	sections := make([]geminiDraftSection, 0, len(items))
	for _, item := range items {
		titles = append(titles, item.Title)
		sections = append(sections, fallbackSectionDraft(item))
	}

	subject := fmt.Sprintf("Commonplace for %s", date.Format("Jan 2"))
	if len(titles) > 0 {
		subject = fmt.Sprintf("%s — and two more wonders for %s", truncate(titles[0], 34), date.Format("Jan 2"))
	}

	return geminiDraft{
		Subject:      subject,
		PreviewText:  fmt.Sprintf("Today's cabinet: %s.", strings.Join(titles, ", ")),
		OpeningTitle: "Three Ways of Paying Attention",
		OpeningNote: []string{
			fmt.Sprintf("Good morning. For %s, today's commonplace book gathers three small invitations to look a little closer — a work from the Art Institute of Chicago, a glimpse outward via NASA's Astronomy Picture of the Day, and a story from the archives of history.", date.Format("Monday, January 2")),
			"Take five unhurried minutes with these three windows onto human craft, cosmic scale, and memory.",
		},
		Sections:    sections,
		ClosingNote: "What caught your eye longest today — the brushwork, the starlight, or the footnote from the past? Keep a corner of it with you as the day unfolds.",
	}
}

func fallbackSectionDraft(item model.SourceItem) geminiDraftSection {
	eyebrowPrefix := map[model.Pillar]string{
		model.PillarArt:     "I. ART & CULTURE",
		model.PillarSpace:   "II. SPACE & SCIENCE",
		model.PillarHistory: "III. HISTORY & CURIOSITIES",
	}[item.Pillar]
	if eyebrowPrefix == "" {
		eyebrowPrefix = strings.ToUpper(item.PillarLabel)
	}

	var kickerParts []string
	if item.Creator != "" {
		kickerParts = append(kickerParts, item.Creator)
	}
	if item.Year != "" {
		kickerParts = append(kickerParts, item.Year)
	}
	if item.Subtitle != "" {
		kickerParts = append(kickerParts, item.Subtitle)
	}

	paras := splitIntoParagraphs(item.Summary, 2)
	if len(item.Highlights) > 0 {
		paras = append(paras, "Also on this day in history: "+strings.Join(item.Highlights, " · "))
	}

	takeaway := fmt.Sprintf("From %s — a reminder that the richest discoveries often live in the public commons, waiting for a quiet minute of attention.", item.SourceName)

	return geminiDraftSection{
		Pillar:         string(item.Pillar),
		Eyebrow:        fmt.Sprintf("%s · %s", eyebrowPrefix, strings.ToUpper(item.SourceName)),
		Headline:       item.Title,
		Kicker:         strings.Join(kickerParts, " · "),
		BodyParagraphs: paras,
		Takeaway:       takeaway,
		GoDeeperLabel:  fmt.Sprintf("Explore further at %s", item.SourceName),
	}
}

func splitIntoParagraphs(text string, maxParas int) []string {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil
	}
	sentences := strings.Split(text, ". ")
	if len(sentences) <= 2 || maxParas <= 1 {
		return []string{text}
	}
	mid := len(sentences) / 2
	p1 := strings.TrimSpace(strings.Join(sentences[:mid], ". "))
	if !strings.HasSuffix(p1, ".") && !strings.HasSuffix(p1, "!") && !strings.HasSuffix(p1, "?") {
		p1 += "."
	}
	p2 := strings.TrimSpace(strings.Join(sentences[mid:], ". "))
	return []string{p1, p2}
}

func cleanParagraphs(in []string) []string {
	out := make([]string, 0, len(in))
	for _, p := range in {
		if trimmed := strings.TrimSpace(p); trimmed != "" {
			out = append(out, trimmed)
		}
	}
	return out
}

func issueNumberForDate(date time.Time) int {
	epoch := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	d := time.Date(date.Year(), date.Month(), date.Day(), 0, 0, 0, 0, time.UTC)
	days := int(d.Sub(epoch).Hours()/24) + 1
	if days < 1 {
		return 1
	}
	return days
}

func estimateReadTime(ed model.Edition) int {
	words := len(strings.Fields(ed.OpeningTitle)) + len(strings.Fields(ed.ClosingNote))
	for _, p := range ed.OpeningNote {
		words += len(strings.Fields(p))
	}
	for _, s := range ed.Sections {
		words += len(strings.Fields(s.Headline)) + len(strings.Fields(s.Takeaway))
		for _, p := range s.BodyParagraphs {
			words += len(strings.Fields(p))
		}
	}
	mins := int(math.Round(float64(words) / 210.0))
	if mins < 2 {
		return 2
	}
	return mins
}

func truncate(s string, max int) string {
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	return string(r[:max-1]) + "…"
}
