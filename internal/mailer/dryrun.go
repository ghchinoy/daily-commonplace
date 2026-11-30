package mailer

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"time"
)

// DryRunMailer writes rendered HTML and plain-text newsletter files to disk
// instead of sending a live email.
type DryRunMailer struct {
	OutputDir string
}

// NewDryRunMailer creates a DryRunMailer writing to outputDir.
func NewDryRunMailer(outputDir string) *DryRunMailer {
	if outputDir == "" {
		outputDir = "./out"
	}
	return &DryRunMailer{OutputDir: outputDir}
}

// Name returns the mailer provider name ("dryrun").
func (d *DryRunMailer) Name() string {
	return "dryrun"
}

// Send writes rendered HTML and plain-text preview files into OutputDir.
func (d *DryRunMailer) Send(_ context.Context, msg Message) (Receipt, error) {
	if err := os.MkdirAll(d.OutputDir, 0o755); err != nil {
		return Receipt{}, fmt.Errorf("dryrun mkdir %q: %w", d.OutputDir, err)
	}

	stamp := msg.IssueDate
	if stamp == "" {
		stamp = time.Now().Format("2006-01-02")
	}

	htmlPath := filepath.Join(d.OutputDir, fmt.Sprintf("commonplace-%s.html", stamp))
	txtPath := filepath.Join(d.OutputDir, fmt.Sprintf("commonplace-%s.txt", stamp))

	if err := os.WriteFile(htmlPath, []byte(msg.HTML), 0o644); err != nil {
		return Receipt{}, fmt.Errorf("dryrun write html: %w", err)
	}
	if err := os.WriteFile(txtPath, []byte(msg.Text), 0o644); err != nil {
		return Receipt{}, fmt.Errorf("dryrun write text: %w", err)
	}

	to := msg.To
	if to == "" {
		to = "(dry-run local file)"
	}

	return Receipt{
		Provider: d.Name(),
		ID:       htmlPath,
		To:       to,
		Detail:   fmt.Sprintf("wrote preview files: %s and %s", htmlPath, txtPath),
	}, nil
}
