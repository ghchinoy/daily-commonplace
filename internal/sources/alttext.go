package sources

import (
	"fmt"
	"strings"
)

func cleanAltText(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func duplicatesCaption(alt, caption string) bool {
	a := strings.TrimRight(strings.ToLower(cleanAltText(alt)), ".")
	c := strings.TrimRight(strings.ToLower(cleanAltText(caption)), ".")
	return a != "" && c != "" && a == c
}

func extractGenericMedium(alt, medium string) (string, bool) {
	cleaned := cleanAltText(alt)
	lower := strings.ToLower(cleaned)
	trimmedLower := strings.TrimRight(lower, ".")

	for _, prefix := range []string{"a work made of ", "work made of "} {
		if strings.HasPrefix(lower, prefix) {
			extracted := strings.TrimRight(strings.TrimSpace(cleaned[len(prefix):]), ".")
			return extracted, true
		}
	}

	cleanedMedium := cleanAltText(medium)
	if cleanedMedium != "" && trimmedLower == strings.TrimRight(strings.ToLower(cleanedMedium), ".") {
		return cleanedMedium, true
	}

	return "", false
}

// normalizeArtworkAlt returns a concise, meaningful text alternative for an
// artwork image under WCAG 2.2 SC 1.1.1. Genuine visual descriptions are
// preserved unless they duplicate the adjacent caption verbatim. Generic
// medium-only strings (such as "A work made of oil on canvas.") or missing alt
// text are enriched with the work title, creator, and medium; if no additional
// visual or medium context exists beyond the visible caption, it returns "" so
// the template renders alt="".
func normalizeArtworkAlt(rawAlt, title, creator, medium, caption string) string {
	alt := cleanAltText(rawAlt)
	title = cleanAltText(title)
	creator = cleanAltText(creator)
	medium = cleanAltText(medium)
	caption = cleanAltText(caption)

	if alt != "" {
		if duplicatesCaption(alt, caption) {
			return ""
		}
		if extractedMedium, isGeneric := extractGenericMedium(alt, medium); isGeneric {
			if medium == "" {
				medium = extractedMedium
			}
		} else if !strings.EqualFold(alt, title) {
			return alt
		}
	}

	if title != "" && medium != "" {
		enriched := fmt.Sprintf("%s (%s)", title, medium)
		if creator != "" {
			enriched = fmt.Sprintf("%s by %s (%s)", title, creator, medium)
		}
		if duplicatesCaption(enriched, caption) {
			return ""
		}
		return enriched
	}

	if caption != "" {
		return ""
	}
	if title != "" && creator != "" {
		return fmt.Sprintf("%s by %s", title, creator)
	}
	return title
}

// normalizeNASAAlt returns a concise text alternative for a NASA APOD image or
// video thumbnail. Distinct visual descriptions from the APOD RSS feed are
// preserved; video thumbnails without distinct alt text identify themselves as
// video thumbnails; non-video images without distinct visual descriptions
// return "" when the visible caption already conveys the title and credit.
func normalizeNASAAlt(rawAlt, title, caption string, isVideo bool) string {
	alt := cleanAltText(rawAlt)
	title = cleanAltText(title)
	caption = cleanAltText(caption)

	if alt != "" && !isGenericAPODTitle(alt) && !duplicatesCaption(alt, caption) && !strings.EqualFold(alt, title) {
		return alt
	}

	if isVideo {
		if title != "" && !isGenericAPODTitle(title) {
			return fmt.Sprintf("Video thumbnail for %s", title)
		}
		return "Featured astronomy video thumbnail"
	}

	if caption != "" {
		return ""
	}
	if !isGenericAPODTitle(title) {
		return title
	}
	return ""
}

// normalizeWikipediaAlt returns a concise text alternative for a Wikipedia
// Featured Article image. Because the Wikimedia featured feed does not provide
// image alt text and ImageCaption already displays the article title and
// description right below the image, it returns "" when a caption is present.
func normalizeWikipediaAlt(imageURL, title, description, caption string) string {
	if strings.TrimSpace(imageURL) == "" {
		return ""
	}
	if cleanAltText(caption) != "" {
		return ""
	}
	title = cleanAltText(title)
	description = cleanAltText(description)
	if title != "" && description != "" {
		return fmt.Sprintf("%s: %s", title, description)
	}
	return title
}
