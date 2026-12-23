package sources

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

const defaultWikimediaBaseURL = "https://api.wikimedia.org/feed/v1/wikipedia/en/featured"

// WikipediaSource fetches Wikipedia's Featured Article and "On This Day"
// historical highlights via the Wikimedia REST API.
type WikipediaSource struct {
	Client    *http.Client
	BaseURL   string
	UserAgent string
}

// NewWikipediaSource creates a new Wikimedia featured feed client.
func NewWikipediaSource(client *http.Client, userAgent string) *WikipediaSource {
	if strings.TrimSpace(userAgent) == "" {
		userAgent = "TheDailyCommonplace/1.0 (personal-newsletter; Go-http-client)"
	}
	return &WikipediaSource{
		Client:    client,
		BaseURL:   defaultWikimediaBaseURL,
		UserAgent: userAgent,
	}
}

// Pillar returns model.PillarHistory.
func (w *WikipediaSource) Pillar() model.Pillar {
	return model.PillarHistory
}

type wikimediaFeedResponse struct {
	TFA *struct {
		Title         string `json:"title"`
		Normalized    string `json:"normalizedtitle"`
		DisplayTitle  string `json:"displaytitle"`
		Description   string `json:"description"`
		Extract       string `json:"extract"`
		OriginalImage *struct {
			Source string `json:"source"`
		} `json:"originalimage"`
		Thumbnail *struct {
			Source string `json:"source"`
		} `json:"thumbnail"`
		ContentURLs *struct {
			Desktop *struct {
				Page string `json:"page"`
			} `json:"desktop"`
		} `json:"content_urls"`
	} `json:"tfa"`
	OnThisDay []struct {
		Text string `json:"text"`
		Year int    `json:"year"`
	} `json:"onthisday"`
}

// Fetch retrieves Wikipedia's Featured Article and "On This Day" highlights for date.
func (w *WikipediaSource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	payload, err := w.fetchFeed(ctx, date)
	if err != nil {
		return model.SourceItem{}, err
	}

	highlights := collectOnThisDayHighlights(payload.OnThisDay, 3)
	dateStr := date.Format("2006-01-02")

	if payload.TFA != nil && strings.TrimSpace(payload.TFA.Extract) != "" {
		return buildWikipediaTFAItem(payload, dateStr, highlights), nil
	}
	if len(highlights) == 0 {
		return model.SourceItem{}, fmt.Errorf("wikimedia feed returned neither featured article nor on-this-day events")
	}
	return buildWikipediaOnThisDayItem(date, dateStr, highlights), nil
}

func (w *WikipediaSource) fetchFeed(ctx context.Context, date time.Time) (wikimediaFeedResponse, error) {
	baseURL := w.BaseURL
	if baseURL == "" {
		baseURL = defaultWikimediaBaseURL
	}

	endpoint := fmt.Sprintf("%s/%04d/%02d/%02d",
		strings.TrimRight(baseURL, "/"),
		date.Year(), int(date.Month()), date.Day(),
	)

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return wikimediaFeedResponse{}, err
	}
	req.Header.Set("User-Agent", w.UserAgent)
	req.Header.Set("Accept", "application/json")

	resp, err := w.Client.Do(req)
	if err != nil {
		return wikimediaFeedResponse{}, fmt.Errorf("wikimedia request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return wikimediaFeedResponse{}, fmt.Errorf("wikimedia api returned status %d", resp.StatusCode)
	}

	var payload wikimediaFeedResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return wikimediaFeedResponse{}, fmt.Errorf("decode wikimedia response: %w", err)
	}
	return payload, nil
}

func collectOnThisDayHighlights(events []struct {
	Text string `json:"text"`
	Year int    `json:"year"`
}, limit int) []string {
	highlights := make([]string, 0, limit)
	for _, ev := range events {
		text := strings.TrimSpace(ev.Text)
		if text == "" {
			continue
		}
		if ev.Year != 0 {
			text = fmt.Sprintf("%d — %s", ev.Year, text)
		}
		highlights = append(highlights, text)
		if len(highlights) == limit {
			break
		}
	}
	return highlights
}

func buildWikipediaTFAItem(payload wikimediaFeedResponse, dateStr string, highlights []string) model.SourceItem {
	tfa := payload.TFA
	title := strings.TrimSpace(tfa.Normalized)
	if title == "" {
		title = strings.ReplaceAll(strings.TrimSpace(tfa.Title), "_", " ")
	}

	imageURL := pickWikipediaImage(tfa)
	sourceURL := "https://en.wikipedia.org/wiki/Main_Page"
	if tfa.ContentURLs != nil && tfa.ContentURLs.Desktop != nil && tfa.ContentURLs.Desktop.Page != "" {
		sourceURL = tfa.ContentURLs.Desktop.Page
	}

	caption := fmt.Sprintf("%s — Wikipedia Featured Article", title)
	if tfa.Description != "" {
		caption = fmt.Sprintf("%s: %s (Wikipedia)", title, tfa.Description)
	}

	return model.SourceItem{
		Pillar:       model.PillarHistory,
		PillarLabel:  "History & Curiosities",
		SourceName:   "Wikipedia Featured & On This Day",
		Date:         dateStr,
		Title:        title,
		Subtitle:     tfa.Description,
		Summary:      strings.TrimSpace(tfa.Extract),
		ImageURL:     imageURL,
		ImageAlt:     normalizeWikipediaAlt(imageURL, title, tfa.Description, caption),
		ImageCaption: caption,
		SourceURL:    sourceURL,
		Highlights:   highlights,
		Metadata: map[string]string{
			"feed_date": dateStr,
			"type":      "featured_article",
		},
	}
}

func pickWikipediaImage(tfa *struct {
	Title         string `json:"title"`
	Normalized    string `json:"normalizedtitle"`
	DisplayTitle  string `json:"displaytitle"`
	Description   string `json:"description"`
	Extract       string `json:"extract"`
	OriginalImage *struct {
		Source string `json:"source"`
	} `json:"originalimage"`
	Thumbnail *struct {
		Source string `json:"source"`
	} `json:"thumbnail"`
	ContentURLs *struct {
		Desktop *struct {
			Page string `json:"page"`
		} `json:"desktop"`
	} `json:"content_urls"`
}) string {
	if tfa.Thumbnail != nil && tfa.Thumbnail.Source != "" {
		return tfa.Thumbnail.Source
	}
	if tfa.OriginalImage != nil && tfa.OriginalImage.Source != "" {
		return tfa.OriginalImage.Source
	}
	return ""
}

func buildWikipediaOnThisDayItem(date time.Time, dateStr string, highlights []string) model.SourceItem {
	return model.SourceItem{
		Pillar:      model.PillarHistory,
		PillarLabel: "History & Curiosities",
		SourceName:  "Wikipedia On This Day",
		Date:        dateStr,
		Title:       fmt.Sprintf("On This Day: %s", date.Format("January 2")),
		Summary:     highlights[0],
		SourceURL:   fmt.Sprintf("https://en.wikipedia.org/wiki/%s", date.Format("January_2")),
		Highlights:  highlights,
		Metadata: map[string]string{
			"feed_date": dateStr,
			"type":      "on_this_day",
		},
	}
}
