package render

import (
	"fmt"
	"math"
	"strconv"
	"strings"
	"testing"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

func parseHexRGB(hex string) (r, g, b float64, err error) {
	s := strings.TrimPrefix(strings.TrimSpace(hex), "#")
	if len(s) != 6 {
		return 0, 0, 0, fmt.Errorf("invalid hex color %q: expected 6 hex digits", hex)
	}
	rv, err := strconv.ParseUint(s[0:2], 16, 8)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid red channel in %q: %w", hex, err)
	}
	gv, err := strconv.ParseUint(s[2:4], 16, 8)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid green channel in %q: %w", hex, err)
	}
	bv, err := strconv.ParseUint(s[4:6], 16, 8)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("invalid blue channel in %q: %w", hex, err)
	}
	return float64(rv) / 255.0, float64(gv) / 255.0, float64(bv) / 255.0, nil
}

func linearizeChannel(c float64) float64 {
	if c <= 0.04045 {
		return c / 12.92
	}
	return math.Pow((c+0.055)/1.055, 2.4)
}

// wcagContrastRatio computes the WCAG 2.2 relative luminance contrast ratio
// between two #RRGGBB hex colors.
func wcagContrastRatio(fgHex, bgHex string) (float64, error) {
	r1, g1, b1, err := parseHexRGB(fgHex)
	if err != nil {
		return 0, err
	}
	r2, g2, b2, err := parseHexRGB(bgHex)
	if err != nil {
		return 0, err
	}
	l1 := 0.2126*linearizeChannel(r1) + 0.7152*linearizeChannel(g1) + 0.0722*linearizeChannel(b1)
	l2 := 0.2126*linearizeChannel(r2) + 0.7152*linearizeChannel(g2) + 0.0722*linearizeChannel(b2)
	if l1 < l2 {
		l1, l2 = l2, l1
	}
	return (l1 + 0.05) / (l2 + 0.05), nil
}

func TestDefaultPalette_WCAGContrast(t *testing.T) {
	const minNormalTextContrast = 4.5
	p := DefaultPalette()

	pairs := []struct {
		name string
		fg   string
		bg   string
	}{
		{name: "HeadingText on CardBg", fg: p.HeadingText, bg: p.CardBg},
		{name: "BodyText on PageBg", fg: p.BodyText, bg: p.PageBg},
		{name: "BodyText on CardBg", fg: p.BodyText, bg: p.CardBg},
		{name: "MutedText on CardBg (masthead metadata, tagline, image captions)", fg: p.MutedText, bg: p.CardBg},
		{name: "MutedText on ClosingBg (closing eyebrow)", fg: p.MutedText, bg: p.ClosingBg},
		{name: "KickerText on CardBg (section kicker)", fg: p.KickerText, bg: p.CardBg},
		{name: "Accent on CardBg (section eyebrow and links)", fg: p.Accent, bg: p.CardBg},
		{name: "TakeawayText on TakeawayBg (pull-quote)", fg: p.TakeawayText, bg: p.TakeawayBg},
		{name: "ClosingText on ClosingBg (closing note)", fg: p.ClosingText, bg: p.ClosingBg},
		{name: "FooterText on CardBg (footer colophon)", fg: p.FooterText, bg: p.CardBg},
		{name: "FooterText on ClosingBg", fg: p.FooterText, bg: p.ClosingBg},
	}

	for _, tc := range pairs {
		t.Run(tc.name, func(t *testing.T) {
			ratio, err := wcagContrastRatio(tc.fg, tc.bg)
			if err != nil {
				t.Fatalf("wcagContrastRatio(%q, %q) error = %v", tc.fg, tc.bg, err)
			}
			t.Logf("%s (%s on %s): %.2f:1", tc.name, tc.fg, tc.bg, ratio)
			if ratio < minNormalTextContrast {
				t.Errorf("%s (%s on %s): contrast ratio = %.2f:1, want >= %.1f:1 (WCAG 2.2 SC 1.4.3)", tc.name, tc.fg, tc.bg, ratio, minNormalTextContrast)
			}
		})
	}
}

func TestWCAGContrastRatio_ReferenceValues(t *testing.T) {
	tests := []struct {
		fg   string
		bg   string
		want float64
	}{
		{fg: "#000000", bg: "#FFFFFF", want: 21.00},
		{fg: "#6D665E", bg: "#FFFFFF", want: 5.66},
		{fg: "#6D665E", bg: "#FCFBF9", want: 5.47},
		{fg: "#756D64", bg: "#FFFFFF", want: 5.09},
		{fg: "#756D64", bg: "#FCFBF9", want: 4.92},
		{fg: "#7A7269", bg: "#FFFFFF", want: 4.73},
		{fg: "#B4532A", bg: "#FFFFFF", want: 4.99},
		{fg: "#8A8177", bg: "#FFFFFF", want: 3.83},
		{fg: "#9A9187", bg: "#FFFFFF", want: 3.10},
	}

	for _, tc := range tests {
		got, err := wcagContrastRatio(tc.fg, tc.bg)
		if err != nil {
			t.Fatalf("wcagContrastRatio(%q, %q) error = %v", tc.fg, tc.bg, err)
		}
		if math.Abs(got-tc.want) > 0.02 {
			t.Errorf("wcagContrastRatio(%q, %q) = %.2f, want %.2f (±0.02)", tc.fg, tc.bg, got, tc.want)
		}
	}
}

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

	// Verify decorative opening divider is hidden from assistive technology.
	wantDivider := `<div aria-hidden="true" style="text-align:center; padding:12px 0 8px 0; font-size:0; line-height:0;">`
	if !strings.Contains(out.HTML, wantDivider) {
		t.Errorf("Renderer.Render(%q).HTML missing aria-hidden decorative opening divider", ed.IssueDate)
	}
	if !strings.Contains(out.HTML, "background-color:#C4B9AA;") {
		t.Errorf("Renderer.Render(%q).HTML missing expected decorative dot color #C4B9AA", ed.IssueDate)
	}

	// Verify literal inline hex colors are emitted with no CSS custom properties
	// or html/template escaping artifacts.
	for _, wantHex := range []string{"color:#6D665E;", "color:#756D64;", "color:#2B2927;", "color:#7A7269;", "color:#B4532A;"} {
		if !strings.Contains(out.HTML, wantHex) {
			t.Errorf("Renderer.Render(%q).HTML missing expected inline hex style %q", ed.IssueDate, wantHex)
		}
	}

	for _, forbidden := range []string{"#8A8177", "#9A9187", "var(--", "ZgotmplZ"} {
		if strings.Contains(out.HTML, forbidden) {
			t.Errorf("Renderer.Render(%q).HTML unexpectedly contains %q", ed.IssueDate, forbidden)
		}
	}

	// Verify email-safe landmarks, semantic blockquote pull-quote, and closing h2 heading.
	for _, wantSemantic := range []string{
		"<header>",
		"</header>",
		`<main id="main-content" tabindex="-1">`,
		"</main>",
		"<footer>",
		"</footer>",
		`<blockquote style="margin:0;">Notice there is no visible door.</blockquote>`,
		"UNTIL TOMORROW\n                      </h2>",
	} {
		if !strings.Contains(out.HTML, wantSemantic) {
			t.Errorf("Renderer.Render(%q).HTML missing semantic markup %q", ed.IssueDate, wantSemantic)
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
