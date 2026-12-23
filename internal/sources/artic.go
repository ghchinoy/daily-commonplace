package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"html"
	"io"
	"log/slog"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

const (
	defaultArticBaseURL     = "https://api.artic.edu/api/v1"
	defaultClevelandBaseURL = "https://openaccess-api.clevelandart.org/api/artworks/"
	// Art Institute of Chicago's /artworks/search endpoint rejects requests beyond
	// 1,000 results (page * limit > 1000) with HTTP 403.
	articPageLimit    = 25
	articMaxPages     = 40
	clevelandMaxPages = 400
)

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// ArticSource fetches a deterministic, date-seeded public-domain artwork
// from the Art Institute of Chicago public API, falling back to the
// Cleveland Museum of Art Open Access API if AIC is unavailable or blocks
// cloud egress IPs.
type ArticSource struct {
	Client          *http.Client
	BaseURL         string
	FallbackBaseURL string
	UserAgent       string
	Logger          *slog.Logger
}

// NewArticSource creates a new Art Institute of Chicago source client.
func NewArticSource(client *http.Client, userAgent string) *ArticSource {
	return &ArticSource{
		Client:          client,
		BaseURL:         defaultArticBaseURL,
		FallbackBaseURL: defaultClevelandBaseURL,
		UserAgent:       userAgent,
		Logger:          slog.Default(),
	}
}

// Pillar returns model.PillarArt.
func (a *ArticSource) Pillar() model.Pillar {
	return model.PillarArt
}

type articSearchResponse struct {
	Config struct {
		IIIFURL string `json:"iiif_url"`
	} `json:"config"`
	Data []articArtwork `json:"data"`
}

type articArtwork struct {
	ID               int    `json:"id"`
	Title            string `json:"title"`
	ArtistDisplay    string `json:"artist_display"`
	DateDisplay      string `json:"date_display"`
	MediumDisplay    string `json:"medium_display"`
	PlaceOfOrigin    string `json:"place_of_origin"`
	DepartmentTitle  string `json:"department_title"`
	StyleTitle       string `json:"style_title"`
	Description      string `json:"description"`
	ShortDescription string `json:"short_description"`
	ImageID          string `json:"image_id"`
	Thumbnail        *struct {
		AltText string `json:"alt_text"`
	} `json:"thumbnail"`
}

// Fetch retrieves a deterministic, date-seeded public-domain artwork for date.
// If the Art Institute of Chicago API fails (for example, Cloudflare 403 on
// cloud egress IPs), it logs diagnostic details and falls back to the
// Cleveland Museum of Art Open Access API.
func (a *ArticSource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	dateStr := date.Format("2006-01-02")
	seed := dateSeed("artic:" + dateStr)
	// Pick a deterministic page (1..articMaxPages) within the API's 1,000-result cap.
	page := int(seed%articMaxPages) + 1

	payload, err := a.fetchArtworkPage(ctx, page)
	if err != nil {
		a.logger().Warn("art institute fetch failed; falling back to cleveland museum of art",
			"date", dateStr,
			"page", page,
			"error", err,
		)
		fallbackItem, fbErr := a.fetchClevelandFallback(ctx, dateStr, seed)
		if fbErr == nil {
			return fallbackItem, nil
		}
		return model.SourceItem{}, fmt.Errorf("%w; cleveland fallback failed: %v", err, fbErr)
	}

	chosen, ok := pickArticArtwork(payload.Data, seed)
	if !ok {
		return model.SourceItem{}, fmt.Errorf("artic returned no public-domain artworks with images on page %d", page)
	}

	return buildArticSourceItem(dateStr, payload.Config.IIIFURL, chosen), nil
}

func (a *ArticSource) logger() *slog.Logger {
	if a.Logger != nil {
		return a.Logger
	}
	return slog.Default()
}

func (a *ArticSource) fetchArtworkPage(ctx context.Context, page int) (articSearchResponse, error) {
	baseURL := a.BaseURL
	if baseURL == "" {
		baseURL = defaultArticBaseURL
	}

	params := url.Values{}
	params.Set("query[term][is_public_domain]", "true")
	params.Set("fields", "id,title,artist_display,date_display,medium_display,place_of_origin,department_title,style_title,description,short_description,image_id,thumbnail")
	params.Set("limit", fmt.Sprintf("%d", articPageLimit))
	params.Set("page", fmt.Sprintf("%d", page))

	endpoint := fmt.Sprintf("%s/artworks/search?%s", strings.TrimRight(baseURL, "/"), params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return articSearchResponse{}, err
	}
	if a.UserAgent != "" {
		req.Header.Set("User-Agent", a.UserAgent)
		req.Header.Set("AIC-User-Agent", a.UserAgent)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.Client.Do(req)
	if err != nil {
		return articSearchResponse{}, fmt.Errorf("artic request (page=%d): %w", page, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		bodySnippet, _ := io.ReadAll(io.LimitReader(resp.Body, 300))
		snippet := strings.Join(strings.Fields(string(bodySnippet)), " ")
		return articSearchResponse{}, fmt.Errorf(
			"artic api returned status %d (page=%d server=%q cf_ray=%q content_type=%q body=%q)",
			resp.StatusCode,
			page,
			resp.Header.Get("Server"),
			resp.Header.Get("CF-Ray"),
			resp.Header.Get("Content-Type"),
			snippet,
		)
	}

	var payload articSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return articSearchResponse{}, fmt.Errorf("decode artic response: %w", err)
	}
	return payload, nil
}

type clevelandResponse struct {
	Data []clevelandArtwork `json:"data"`
}

type clevelandArtwork struct {
	ID              int      `json:"id"`
	Title           string   `json:"title"`
	CreationDate    string   `json:"creation_date"`
	Technique       string   `json:"technique"`
	Culture         []string `json:"culture"`
	Department      string   `json:"department"`
	WallDescription string   `json:"wall_description"`
	Description     string   `json:"description"`
	URL             string   `json:"url"`
	Creators        []struct {
		Description string `json:"description"`
	} `json:"creators"`
	Images *struct {
		Web *struct {
			URL string `json:"url"`
		} `json:"web"`
	} `json:"images"`
}

func (a *ArticSource) fetchClevelandFallback(ctx context.Context, dateStr string, seed uint64) (model.SourceItem, error) {
	baseURL := a.FallbackBaseURL
	if baseURL == "" {
		baseURL = defaultClevelandBaseURL
	}

	skip := int(seed%clevelandMaxPages) * articPageLimit
	params := url.Values{}
	params.Set("cc0", "1")
	params.Set("has_image", "1")
	params.Set("limit", fmt.Sprintf("%d", articPageLimit))
	params.Set("skip", fmt.Sprintf("%d", skip))

	endpoint := fmt.Sprintf("%s?%s", strings.TrimRight(baseURL, "/"), params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return model.SourceItem{}, err
	}
	if a.UserAgent != "" {
		req.Header.Set("User-Agent", a.UserAgent)
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.Client.Do(req)
	if err != nil {
		return model.SourceItem{}, fmt.Errorf("cleveland request (skip=%d): %w", skip, err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return model.SourceItem{}, fmt.Errorf("cleveland api returned status %d (skip=%d)", resp.StatusCode, skip)
	}

	var payload clevelandResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return model.SourceItem{}, fmt.Errorf("decode cleveland response: %w", err)
	}

	chosen, ok := pickClevelandArtwork(payload.Data, seed)
	if !ok {
		return model.SourceItem{}, fmt.Errorf("cleveland returned no artworks with images at skip=%d", skip)
	}
	return buildClevelandSourceItem(dateStr, chosen), nil
}

func pickClevelandArtwork(artworks []clevelandArtwork, seed uint64) (clevelandArtwork, bool) {
	candidates := make([]clevelandArtwork, 0, len(artworks))
	withDesc := make([]clevelandArtwork, 0, len(artworks))
	for _, w := range artworks {
		if strings.TrimSpace(w.Title) == "" || w.Images == nil || w.Images.Web == nil || strings.TrimSpace(w.Images.Web.URL) == "" {
			continue
		}
		candidates = append(candidates, w)
		if strings.TrimSpace(w.WallDescription) != "" || strings.TrimSpace(w.Description) != "" {
			withDesc = append(withDesc, w)
		}
	}
	pool := withDesc
	if len(pool) == 0 {
		pool = candidates
	}
	if len(pool) == 0 {
		return clevelandArtwork{}, false
	}
	return pool[int(seed/clevelandMaxPages)%len(pool)], true
}

func buildClevelandSourceItem(dateStr string, chosen clevelandArtwork) model.SourceItem {
	creator := ""
	if len(chosen.Creators) > 0 {
		creator = strings.TrimSpace(chosen.Creators[0].Description)
	}
	origin := strings.Join(chosen.Culture, ", ")

	summary := cleanHTML(chosen.WallDescription)
	if summary == "" {
		summary = cleanHTML(chosen.Description)
	}
	if summary == "" {
		var parts []string
		if chosen.Technique != "" {
			parts = append(parts, chosen.Technique)
		}
		if origin != "" {
			parts = append(parts, "Culture: "+origin)
		}
		if chosen.Department != "" {
			parts = append(parts, "Department: "+chosen.Department)
		}
		summary = fmt.Sprintf("A CC0 public-domain work in the Cleveland Museum of Art collection (%s).", strings.Join(parts, "; "))
	}

	captionParts := []string{chosen.Title}
	if creator != "" {
		captionParts = append(captionParts, creator)
	}
	if chosen.CreationDate != "" {
		captionParts = append(captionParts, chosen.CreationDate)
	}
	caption := strings.Join(captionParts, " — ") + " (Cleveland Museum of Art, CC0 Public Domain)"

	sourceURL := strings.TrimSpace(chosen.URL)
	if sourceURL == "" {
		sourceURL = fmt.Sprintf("https://www.clevelandart.org/art/%d", chosen.ID)
	}

	return model.SourceItem{
		Pillar:       model.PillarArt,
		PillarLabel:  "Art & Culture",
		SourceName:   "Cleveland Museum of Art",
		Date:         dateStr,
		Title:        chosen.Title,
		Subtitle:     chosen.Technique,
		Creator:      creator,
		Year:         chosen.CreationDate,
		Summary:      summary,
		ImageURL:     strings.TrimSpace(chosen.Images.Web.URL),
		ImageAlt:     normalizeArtworkAlt("", chosen.Title, creator, chosen.Technique, caption),
		ImageCaption: caption,
		SourceURL:    sourceURL,
		Metadata: map[string]string{
			"artwork_id": fmt.Sprintf("%d", chosen.ID),
			"medium":     chosen.Technique,
			"origin":     origin,
			"department": chosen.Department,
			"fallback":   "cleveland-museum-of-art",
		},
	}
}

func pickArticArtwork(artworks []articArtwork, seed uint64) (articArtwork, bool) {
	candidates := make([]articArtwork, 0, len(artworks))
	withDesc := make([]articArtwork, 0, len(artworks))
	for _, w := range artworks {
		if strings.TrimSpace(w.ImageID) == "" || strings.TrimSpace(w.Title) == "" {
			continue
		}
		candidates = append(candidates, w)
		if strings.TrimSpace(w.Description) != "" || strings.TrimSpace(w.ShortDescription) != "" {
			withDesc = append(withDesc, w)
		}
	}
	pool := withDesc
	if len(pool) == 0 {
		pool = candidates
	}
	if len(pool) == 0 {
		return articArtwork{}, false
	}
	return pool[int(seed/articMaxPages)%len(pool)], true
}

func buildArticSourceItem(dateStr, rawIIIF string, chosen articArtwork) model.SourceItem {
	iiifBase := strings.TrimRight(rawIIIF, "/")
	if iiifBase == "" {
		iiifBase = "https://www.artic.edu/iiif/2"
	}
	imageURL := fmt.Sprintf("%s/%s/full/843,/0/default.jpg", iiifBase, chosen.ImageID)
	creator := firstLine(chosen.ArtistDisplay)
	caption := buildArticCaption(chosen, creator)
	rawAlt := ""
	if chosen.Thumbnail != nil {
		rawAlt = chosen.Thumbnail.AltText
	}
	altText := normalizeArtworkAlt(rawAlt, chosen.Title, creator, chosen.MediumDisplay, caption)

	return model.SourceItem{
		Pillar:       model.PillarArt,
		PillarLabel:  "Art & Culture",
		SourceName:   "Art Institute of Chicago",
		Date:         dateStr,
		Title:        chosen.Title,
		Subtitle:     chosen.MediumDisplay,
		Creator:      creator,
		Year:         chosen.DateDisplay,
		Summary:      buildArticSummary(chosen),
		ImageURL:     imageURL,
		ImageAlt:     altText,
		ImageCaption: caption,
		SourceURL:    fmt.Sprintf("https://www.artic.edu/artworks/%d", chosen.ID),
		Metadata: map[string]string{
			"artwork_id": fmt.Sprintf("%d", chosen.ID),
			"medium":     chosen.MediumDisplay,
			"origin":     chosen.PlaceOfOrigin,
			"department": chosen.DepartmentTitle,
			"style":      chosen.StyleTitle,
		},
	}
}

func buildArticSummary(chosen articArtwork) string {
	if s := cleanHTML(chosen.Description); s != "" {
		return s
	}
	if s := cleanHTML(chosen.ShortDescription); s != "" {
		return s
	}
	var parts []string
	if chosen.MediumDisplay != "" {
		parts = append(parts, chosen.MediumDisplay)
	}
	if chosen.PlaceOfOrigin != "" {
		parts = append(parts, "Origin: "+chosen.PlaceOfOrigin)
	}
	if chosen.DepartmentTitle != "" {
		parts = append(parts, "Department: "+chosen.DepartmentTitle)
	}
	if chosen.StyleTitle != "" {
		parts = append(parts, "Style: "+chosen.StyleTitle)
	}
	return fmt.Sprintf("A public-domain work in the Art Institute of Chicago collection (%s).", strings.Join(parts, "; "))
}

func buildArticCaption(chosen articArtwork, creator string) string {
	captionParts := []string{chosen.Title}
	if creator != "" {
		captionParts = append(captionParts, creator)
	}
	if chosen.DateDisplay != "" {
		captionParts = append(captionParts, chosen.DateDisplay)
	}
	return strings.Join(captionParts, " — ") + " (Art Institute of Chicago, Public Domain)"
}

func dateSeed(key string) uint64 {
	h := fnv.New64a()
	_, _ = h.Write([]byte(key))
	return h.Sum64()
}

func cleanHTML(raw string) string {
	if strings.TrimSpace(raw) == "" {
		return ""
	}
	noTags := htmlTagRe.ReplaceAllString(raw, " ")
	unescaped := html.UnescapeString(noTags)
	fields := strings.Fields(unescaped)
	return strings.Join(fields, " ")
}

func firstLine(s string) string {
	s = strings.TrimSpace(s)
	if idx := strings.IndexByte(s, '\n'); idx >= 0 {
		return strings.TrimSpace(s[:idx])
	}
	return s
}
