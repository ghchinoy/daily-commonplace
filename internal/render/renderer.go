// Package render compiles embedded email-safe HTML and plain-text templates
// for newsletter editions.
package render

import (
	"bytes"
	"embed"
	"fmt"
	htmltmpl "html/template"
	texttmpl "text/template"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

//go:embed templates/newsletter.html templates/newsletter.txt
var templateFS embed.FS

// Palette holds the semantic hex color tokens for the HTML newsletter template.
// All normal-text foreground/background pairs are verified against WCAG 2.2
// Level AA (4.5:1 minimum contrast) in renderer_test.go.
type Palette struct {
	// Surfaces and backgrounds.
	PageBg     string // #FAF8F5 - warm paper page background (and hidden preheader)
	CardBg     string // #FFFFFF - main 620px editorial column background
	TakeawayBg string // #FAF6F0 - pull-quote callout background
	ClosingBg  string // #FCFBF9 - closing note section background

	// Borders and decorative accents.
	CardBorder    string // #EAE5DC - outer card border
	DividerBorder string // #EFEAE2 - section and image hairline dividers
	LinkUnderline string // #DFC4B5 - subtle underline on "Go Deeper" links
	DecorDots     string // #C4B9AA - decorative opening divider dots (aria-hidden="true")

	// Foreground text tokens.
	HeadingText  string // #1A1918 - masthead title and section headlines
	BodyText     string // #2B2927 - opening note and essay body copy
	TakeawayText string // #3D3833 - pull-quote text on TakeawayBg
	ClosingText  string // #4A453F - closing note prose on ClosingBg
	MutedText    string // #6D665E - masthead metadata, tagline, image captions, closing eyebrow
	KickerText   string // #7A7269 - section kicker metadata
	FooterText   string // #756D64 - footer colophon text
	Accent       string // #B4532A - top bar, section eyebrows, links, takeaway accent border
}

// DefaultPalette returns the accessible warm-editorial palette for newsletter HTML.
func DefaultPalette() Palette {
	return Palette{
		PageBg:        "#FAF8F5",
		CardBg:        "#FFFFFF",
		TakeawayBg:    "#FAF6F0",
		ClosingBg:     "#FCFBF9",
		CardBorder:    "#EAE5DC",
		DividerBorder: "#EFEAE2",
		LinkUnderline: "#DFC4B5",
		DecorDots:     "#C4B9AA",
		HeadingText:   "#1A1918",
		BodyText:      "#2B2927",
		TakeawayText:  "#3D3833",
		ClosingText:   "#4A453F",
		MutedText:     "#6D665E",
		KickerText:    "#7A7269",
		FooterText:    "#756D64",
		Accent:        "#B4532A",
	}
}

type htmlTemplateData struct {
	model.Edition
	Palette Palette
}

// Rendered holds both the Substack-styled HTML and plain-text versions of an Edition.
type Rendered struct {
	HTML string
	Text string
}

// Renderer compiles and renders newsletter Editions into email-safe HTML and plain text.
type Renderer struct {
	htmlTmpl *htmltmpl.Template
	textTmpl *texttmpl.Template
	palette  Palette
}

// New creates a Renderer with embedded templates.
func New() (*Renderer, error) {
	ht, err := htmltmpl.ParseFS(templateFS, "templates/newsletter.html")
	if err != nil {
		return nil, fmt.Errorf("parse html template: %w", err)
	}
	tt, err := texttmpl.ParseFS(templateFS, "templates/newsletter.txt")
	if err != nil {
		return nil, fmt.Errorf("parse text template: %w", err)
	}
	return &Renderer{
		htmlTmpl: ht,
		textTmpl: tt,
		palette:  DefaultPalette(),
	}, nil
}

// Render renders an Edition to both HTML and plain text.
func (r *Renderer) Render(edition model.Edition) (Rendered, error) {
	var htmlBuf bytes.Buffer
	data := htmlTemplateData{
		Edition: edition,
		Palette: r.palette,
	}
	if err := r.htmlTmpl.Execute(&htmlBuf, data); err != nil {
		return Rendered{}, fmt.Errorf("execute html template: %w", err)
	}
	var textBuf bytes.Buffer
	if err := r.textTmpl.Execute(&textBuf, edition); err != nil {
		return Rendered{}, fmt.Errorf("execute text template: %w", err)
	}
	return Rendered{
		HTML: htmlBuf.String(),
		Text: textBuf.String(),
	}, nil
}
