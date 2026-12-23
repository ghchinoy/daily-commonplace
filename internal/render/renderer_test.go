package render

import (
	"strings"
	"testing"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

func TestRenderer_HTMLAndText(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}

	ed := model.Edition{
		Title:         "The Daily Commonplace",
		Tagline:       "Art, cosmos, and history.",
		IssueDate:     "2026-11-20",
		FormattedDate: "Friday, November 20, 2026",
		IssueNumber:   324,
		ReadTimeMin:   4,
		Subject:       "Light in Dark Rooms",
		PreviewText:   "Three quiet wonders.",
		OpeningTitle:  "Keeping the Lamp Lit",
		OpeningNote:   []string{"Welcome to today's edition."},
		Sections: []model.Section{
			{
				Pillar:         model.PillarArt,
				Eyebrow:        "I. ART & CULTURE",
				Headline:       "Nighthawks",
				Kicker:         "Edward Hopper · 1942",
				BodyParagraphs: []string{"A late-night glow in oil on canvas."},
				Takeaway:       "Notice there is no visible door.",
				GoDeeperLabel:  "See the full work",
				GoDeeperURL:    "https://www.artic.edu/artworks/111628",
				ImageURL:       "https://www.artic.edu/iiif/2/example/full/843,/0/default.jpg",
				ImageAlt:       "Nighthawks painting",
				ImageCaption:   "Edward Hopper, Nighthawks (1942)",
			},
		},
		ClosingNote: "Until tomorrow.",
	}

	out, err := r.Render(ed)
	if err != nil {
		t.Fatalf("Renderer.Render(%q) error = %v", ed.IssueDate, err)
	}

	for _, want := range []string{"The Daily Commonplace", "Keeping the Lamp Lit", "Nighthawks", "https://www.artic.edu/artworks/111628", "Notice there is no visible door."} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("Renderer.Render(%q).HTML missing expected substring %q", ed.IssueDate, want)
		}
		if !strings.Contains(out.Text, want) {
			t.Errorf("Renderer.Render(%q).Text missing expected substring %q", ed.IssueDate, want)
		}
	}
}

func TestRenderer_FeaturedImagesNotWrappedInAnchors(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}

	ed := model.Edition{
		Title:         "The Daily Commonplace",
		IssueDate:     "2026-11-20",
		FormattedDate: "Friday, November 20, 2026",
		IssueNumber:   324,
		ReadTimeMin:   4,
		Subject:       "Light in Dark Rooms",
		Sections: []model.Section{
			{
				Pillar:         model.PillarArt,
				Eyebrow:        "I. ART & CULTURE",
				Headline:       "Nighthawks",
				BodyParagraphs: []string{"A late-night diner scene."},
				GoDeeperLabel:  "See the full work",
				GoDeeperURL:    "https://www.artic.edu/artworks/111628",
				ImageURL:       "https://www.artic.edu/iiif/2/example/full/843,/0/default.jpg",
				ImageAlt:       "Nighthawks by Edward Hopper (Oil on canvas)",
				ImageCaption:   "Nighthawks — Edward Hopper — 1942 (Art Institute of Chicago, Public Domain)",
			},
			{
				Pillar:         model.PillarSpace,
				Eyebrow:        "II. SPACE & SCIENCE",
				Headline:       "Auroras Dancing Over Iceland",
				BodyParagraphs: []string{"Solar particles illuminate the Arctic sky."},
				GoDeeperLabel:  "View on NASA APOD",
				GoDeeperURL:    "https://apod.nasa.gov/apod/ap261120.html",
				ImageURL:       "https://apod.nasa.gov/apod/image/thumb.jpg",
				ImageAlt:       "Video thumbnail for Auroras Dancing Over Iceland",
				ImageCaption:   "Auroras Dancing Over Iceland — Credit: Jane Astronomer (NASA APOD)",
				IsVideo:        true,
				VideoURL:       "https://www.youtube.com/embed/example",
			},
			{
				Pillar:         model.PillarHistory,
				Eyebrow:        "III. HISTORY & CURIOSITIES",
				Headline:       "Antikythera mechanism",
				BodyParagraphs: []string{"An ancient Greek hand-powered orrery."},
				GoDeeperLabel:  "Read on Wikipedia",
				GoDeeperURL:    "https://en.wikipedia.org/wiki/Antikythera_mechanism",
				ImageURL:       "https://upload.wikimedia.org/thumb.jpg",
				ImageAlt:       "",
				ImageCaption:   "Antikythera mechanism: Ancient Greek hand-powered orrery (Wikipedia)",
			},
		},
	}

	out, err := r.Render(ed)
	if err != nil {
		t.Fatalf("Renderer.Render() error = %v", err)
	}

	// Ensure no <a> element wraps any <img> element in the rendered email HTML.
	if strings.Contains(out.HTML, "</a>\n                  </td>") || strings.Contains(out.HTML, `style="display:block; text-decoration:none;"`) {
		t.Errorf("Renderer.Render().HTML still wraps featured <img> in an <a> element")
	}

	for _, want := range []string{
		`alt="Nighthawks by Edward Hopper (Oil on canvas)"`,
		`alt="Video thumbnail for Auroras Dancing Over Iceland"`,
		`alt=""`,
		`<a href="https://www.youtube.com/embed/example"`,
		`Watch today's featured video`,
	} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("Renderer.Render().HTML missing expected substring %q", want)
		}
	}

	// Verify browser-only preview toolbar styles never leak into Renderer email output.
	if strings.Contains(out.HTML, "commonplace-preview-bar") || strings.Contains(out.HTML, "cp-sr-only") {
		t.Errorf("Renderer.Render().HTML unexpectedly contains preview toolbar markup or CSS")
	}
}
