package editorial

import (
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func sampleItems() []model.SourceItem {
	return []model.SourceItem{
		{
			Pillar:      model.PillarArt,
			PillarLabel: "Art & Culture",
			SourceName:  "Art Institute of Chicago",
			Title:       "Nighthawks",
			Creator:     "Edward Hopper",
			Year:        "1942",
			Summary:     "Four figures sit inside a glowing late-night diner.",
			ImageURL:    "https://www.artic.edu/iiif/2/example/full/843,/0/default.jpg",
			SourceURL:   "https://www.artic.edu/artworks/111628",
		},
		{
			Pillar:      model.PillarSpace,
			PillarLabel: "Space & Science",
			SourceName:  "NASA APOD",
			Title:       "The Pillars of Creation",
			Summary:     "Towering columns of interstellar gas and dust in the Eagle Nebula.",
			ImageURL:    "https://apod.nasa.gov/apod/image/pillars.jpg",
			SourceURL:   "https://apod.nasa.gov/apod/ap261120.html",
		},
		{
			Pillar:      model.PillarHistory,
			PillarLabel: "History & Curiosities",
			SourceName:  "Wikipedia",
			Title:       "Library of Alexandria",
			Summary:     "One of the largest and most significant libraries of the ancient world.",
			SourceURL:   "https://en.wikipedia.org/wiki/Library_of_Alexandria",
		},
	}
}

func TestEditorialWriter_Fallback(t *testing.T) {
	cfg := config.Load()
	cfg.GeminiAPIKey = ""
	cfg.GoogleCloudProject = ""

	w := NewWriter(cfg, nil, nil)
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	ed, err := w.Compose(t.Context(), date, items)
	if err != nil {
		t.Fatalf("Compose(%v, %d items) error = %v", date, len(items), err)
	}
	if ed.GeneratedBy != "template-fallback" {
		t.Errorf("Compose(%v, %d items).GeneratedBy = %q, want %q", date, len(items), ed.GeneratedBy, "template-fallback")
	}
	if len(ed.Sections) != 3 {
		t.Fatalf("len(Compose(%v, %d items).Sections) = %d, want 3", date, len(items), len(ed.Sections))
	}
	if ed.ReadTimeMin < 2 {
		t.Errorf("Compose(%v, %d items).ReadTimeMin = %d, want >= 2", date, len(items), ed.ReadTimeMin)
	}
}

func TestEditorialWriter_GeminiMock(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			body := `{
				"candidates": [{
					"content": {
						"parts": [{
							"text": "{\"subject\":\"Light in Dark Rooms\",\"preview_text\":\"A diner, a nebula, and an ancient library.\",\"opening_title\":\"Keeping the Lamp Lit\",\"opening_note\":[\"Three small sanctuaries of light against the dark.\"],\"sections\":[{\"pillar\":\"art\",\"eyebrow\":\"I. ART & CULTURE\",\"headline\":\"Hopper's Quiet Aquarium of Light\",\"kicker\":\"Edward Hopper · 1942\",\"body_paragraphs\":[\"Hopper paints solitude without loneliness.\"],\"takeaway\":\"Notice there is no visible door into the diner.\",\"go_deeper_label\":\"View at the Art Institute\"}],\"closing_note\":\"Carry a little light into your afternoon.\"}"
						}]
					}
				}]
			}`
			return &http.Response{
				StatusCode: http.StatusOK,
				Header:     http.Header{"Content-Type": []string{"application/json"}},
				Body:       io.NopCloser(strings.NewReader(body)),
			}, nil
		}),
	}

	cfg := config.Load()
	cfg.GeminiAPIKey = "test-key"
	cfg.GeminiModel = "gemini-2.5-flash"

	w := NewWriter(cfg, client, nil)
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	items := sampleItems()

	ed, err := w.Compose(t.Context(), date, items)
	if err != nil {
		t.Fatalf("Compose(%v, %d items) error = %v", date, len(items), err)
	}
	if !strings.HasPrefix(ed.GeneratedBy, "gemini-api:") {
		t.Errorf("Compose(%v, %d items).GeneratedBy = %q, want prefix %q", date, len(items), ed.GeneratedBy, "gemini-api:")
	}
	if ed.Subject != "Light in Dark Rooms" {
		t.Errorf("Compose(%v, %d items).Subject = %q, want %q", date, len(items), ed.Subject, "Light in Dark Rooms")
	}
	wantURL := "https://www.artic.edu/artworks/111628"
	if ed.Sections[0].GoDeeperURL != wantURL {
		t.Errorf("Compose(%v, %d items).Sections[0].GoDeeperURL = %q, want %q", date, len(items), ed.Sections[0].GoDeeperURL, wantURL)
	}
}
