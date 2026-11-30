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
