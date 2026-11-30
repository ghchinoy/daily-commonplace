// Package model defines the domain types shared across source fetchers,
// editorial synthesis, rendering, and delivery.
package model

import "time"

// Pillar identifies one of the three daily learning pillars.
type Pillar string

// Supported daily learning pillars.
const (
	PillarArt     Pillar = "art"
	PillarSpace   Pillar = "space"
	PillarHistory Pillar = "history"
)

// SourceItem represents the raw curated item fetched from a public API.
type SourceItem struct {
	Pillar       Pillar            `json:"pillar"`
	PillarLabel  string            `json:"pillar_label"`
	SourceName   string            `json:"source_name"`
	Date         string            `json:"date"`
	Title        string            `json:"title"`
	Subtitle     string            `json:"subtitle,omitempty"`
	Creator      string            `json:"creator,omitempty"`
	Year         string            `json:"year,omitempty"`
	Summary      string            `json:"summary"`
	ImageURL     string            `json:"image_url,omitempty"`
	ImageAlt     string            `json:"image_alt,omitempty"`
	ImageCaption string            `json:"image_caption,omitempty"`
	IsVideo      bool              `json:"is_video,omitempty"`
	VideoURL     string            `json:"video_url,omitempty"`
	SourceURL    string            `json:"source_url"`
	Highlights   []string          `json:"highlights,omitempty"`
	Metadata     map[string]string `json:"metadata,omitempty"`
}

// Section represents a polished editorial section inside a newsletter edition.
type Section struct {
	Pillar            Pillar     `json:"pillar"`
	Eyebrow           string     `json:"eyebrow"`
	Headline          string     `json:"headline"`
	Kicker            string     `json:"kicker,omitempty"`
	BodyParagraphs    []string   `json:"body_paragraphs"`
	Takeaway          string     `json:"takeaway"`
	GoDeeperLabel     string     `json:"go_deeper_label"`
	GoDeeperURL       string     `json:"go_deeper_url"`
	ImageURL          string     `json:"image_url,omitempty"`
	ImageAlt          string     `json:"image_alt,omitempty"`
	ImageCaption      string     `json:"image_caption,omitempty"`
	IsVideo           bool       `json:"is_video,omitempty"`
	VideoURL          string     `json:"video_url,omitempty"`
	SourceAttribution string     `json:"source_attribution"`
	Raw               SourceItem `json:"raw"`
}

// Edition is a complete daily issue of the newsletter.
type Edition struct {
	Title         string    `json:"title"`
	Tagline       string    `json:"tagline"`
	IssueDate     string    `json:"issue_date"`
	FormattedDate string    `json:"formatted_date"`
	IssueNumber   int       `json:"issue_number"`
	ReadTimeMin   int       `json:"read_time_min"`
	Subject       string    `json:"subject"`
	PreviewText   string    `json:"preview_text"`
	OpeningTitle  string    `json:"opening_title"`
	OpeningNote   []string  `json:"opening_note"`
	Sections      []Section `json:"sections"`
	ClosingNote   string    `json:"closing_note"`
	GeneratedBy   string    `json:"generated_by"`
	GeneratedAt   time.Time `json:"generated_at"`
}
