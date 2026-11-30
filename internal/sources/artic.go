package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"html"
	"net/http"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

const (
	defaultArticBaseURL = "https://api.artic.edu/api/v1"
	// Art Institute of Chicago's /artworks/search endpoint rejects requests beyond
	// 1,000 results (page * limit > 1000) with HTTP 403.
	articPageLimit = 25
	articMaxPages  = 40
)

var htmlTagRe = regexp.MustCompile(`<[^>]+>`)

// ArticSource fetches a deterministic, date-seeded public-domain artwork
// from the Art Institute of Chicago public API.
type ArticSource struct {
	Client    *http.Client
	BaseURL   string
	UserAgent string
}

// NewArticSource creates a new Art Institute of Chicago source client.
func NewArticSource(client *http.Client, userAgent string) *ArticSource {
	return &ArticSource{
		Client:    client,
		BaseURL:   defaultArticBaseURL,
		UserAgent: userAgent,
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
func (a *ArticSource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	dateStr := date.Format("2006-01-02")
	seed := dateSeed("artic:" + dateStr)
	// Pick a deterministic page (1..articMaxPages) within the API's 1,000-result cap.
	page := int(seed%articMaxPages) + 1

	payload, err := a.fetchArtworkPage(ctx, page)
	if err != nil {
		return model.SourceItem{}, err
	}

	chosen, ok := pickArticArtwork(payload.Data, seed)
	if !ok {
		return model.SourceItem{}, fmt.Errorf("artic returned no public-domain artworks with images on page %d", page)
	}

	return buildArticSourceItem(dateStr, payload.Config.IIIFURL, chosen), nil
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
	}
	req.Header.Set("Accept", "application/json")

	resp, err := a.Client.Do(req)
	if err != nil {
		return articSearchResponse{}, fmt.Errorf("artic request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return articSearchResponse{}, fmt.Errorf("artic api returned status %d", resp.StatusCode)
	}

	var payload articSearchResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return articSearchResponse{}, fmt.Errorf("decode artic response: %w", err)
	}
	return payload, nil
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
	altText := chosen.Title
	if chosen.Thumbnail != nil && strings.TrimSpace(chosen.Thumbnail.AltText) != "" {
		altText = strings.TrimSpace(chosen.Thumbnail.AltText)
	}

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
		ImageCaption: buildArticCaption(chosen, creator),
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
