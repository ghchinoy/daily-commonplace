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

// Rendered holds both the Substack-styled HTML and plain-text versions of an Edition.
type Rendered struct {
	HTML string
	Text string
}

// Renderer compiles and renders newsletter Editions into email-safe HTML and plain text.
type Renderer struct {
	htmlTmpl *htmltmpl.Template
	textTmpl *texttmpl.Template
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
	}, nil
}

// Render renders an Edition to both HTML and plain text.
func (r *Renderer) Render(edition model.Edition) (Rendered, error) {
	var htmlBuf bytes.Buffer
	if err := r.htmlTmpl.Execute(&htmlBuf, edition); err != nil {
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
