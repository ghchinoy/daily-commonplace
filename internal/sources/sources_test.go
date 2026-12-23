package sources

import (
	"context"
	"errors"
	"io"
	"net"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func jsonResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": []string{"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestArticSource_FetchDeterministicAndHTMLClean(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if !strings.Contains(r.URL.Path, "/artworks/search") {
				t.Fatalf("ArticSource.Fetch request path = %q, want substring %q", r.URL.Path, "/artworks/search")
			}
			return jsonResponse(http.StatusOK, `{
				"config": {"iiif_url": "https://www.artic.edu/iiif/2"},
				"data": [
					{
						"id": 27992,
						"title": "A Sunday on La Grande Jatte — 1884",
						"artist_display": "Georges Seurat\nFrench, 1859-1891",
						"date_display": "1884/86",
						"medium_display": "Oil on canvas",
						"place_of_origin": "France",
						"department_title": "Painting and Sculpture of Europe",
						"description": "<p>Seurat painted <em>La Grande Jatte</em> using tiny dots of color.</p>",
						"image_id": "2d484387-2509-5e8e-2c43-22f9981972eb",
						"thumbnail": {"alt_text": "Pointillist painting of Parisians relaxing by the Seine"}
					}
				]
			}`), nil
		}),
	}

	src := NewArticSource(client, "TestAgent/1.0")
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("ArticSource.Fetch(%v) error = %v", date, err)
	}

	if item.Pillar != model.PillarArt {
		t.Errorf("ArticSource.Fetch(%v).Pillar = %q, want %q", date, item.Pillar, model.PillarArt)
	}
	if item.Creator != "Georges Seurat" {
		t.Errorf("ArticSource.Fetch(%v).Creator = %q, want %q", date, item.Creator, "Georges Seurat")
	}
	if strings.Contains(item.Summary, "<p>") || strings.Contains(item.Summary, "<em>") {
		t.Errorf("ArticSource.Fetch(%v).Summary = %q, want HTML tags stripped", date, item.Summary)
	}
	wantImg := "https://www.artic.edu/iiif/2/2d484387-2509-5e8e-2c43-22f9981972eb/full/843,/0/default.jpg"
	if item.ImageURL != wantImg {
		t.Errorf("ArticSource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, wantImg)
	}
}

func TestArticSource_PaginationStaysWithin1000ResultCap(t *testing.T) {
	var requestedPages []int
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			q := r.URL.Query()
			var page, limit int
			_, _ = io.WriteString(io.Discard, q.Get("page"))
			if p := q.Get("page"); p != "" {
				for _, ch := range p {
					page = page*10 + int(ch-'0')
				}
			}
			if l := q.Get("limit"); l != "" {
				for _, ch := range l {
					limit = limit*10 + int(ch-'0')
				}
			}
			if page < 1 || limit < 1 || page*limit > 1000 {
				t.Errorf("ArticSource requested page=%d limit=%d (offset=%d), exceeds 1000-result cap", page, limit, (page-1)*limit)
			}
			requestedPages = append(requestedPages, page)
			return jsonResponse(http.StatusOK, `{
				"config": {"iiif_url": "https://www.artic.edu/iiif/2"},
				"data": [{"id": 1, "title": "Test Work", "image_id": "abc"}]
			}`), nil
		}),
	}

	src := NewArticSource(client, "TestAgent/1.0")
	start := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i := 0; i < 365; i++ {
		day := start.AddDate(0, 0, i)
		if _, err := src.Fetch(t.Context(), day); err != nil {
			t.Fatalf("ArticSource.Fetch(%v) error = %v", day, err)
		}
	}
	if len(requestedPages) != 365 {
		t.Fatalf("requested %d pages, want 365", len(requestedPages))
	}
}

func TestArticSource_FallsBackToClevelandMuseumOn403(t *testing.T) {
	var sawAICUserAgent bool
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "api.artic.edu") {
				sawAICUserAgent = r.Header.Get("AIC-User-Agent") == "TestAgent/1.0"
				return &http.Response{
					StatusCode: http.StatusForbidden,
					Header: http.Header{
						"Server":       []string{"cloudflare"},
						"CF-Ray":       []string{"test-ray-123"},
						"Content-Type": []string{"text/html"},
					},
					Body: io.NopCloser(strings.NewReader("<html>Attention Required! | Cloudflare</html>")),
				}, nil
			}
			if strings.Contains(r.URL.Host, "openaccess-api.clevelandart.org") {
				return jsonResponse(http.StatusOK, `{
					"data": [
						{
							"id": 128391,
							"title": "Portrait of a Family Playing Music",
							"creation_date": "1663",
							"technique": "oil on canvas",
							"culture": ["Netherlands"],
							"department": "European Painting and Sculpture",
							"wall_description": "A warm Dutch interior scene.",
							"url": "https://clevelandart.org/art/1951.355",
							"creators": [{"description": "Pieter de Hooch (Dutch, 1629–1684)"}],
							"images": {"web": {"url": "https://openaccess-cdn.clevelandart.org/1951.355/1951.355_web.jpg"}}
						}
					]
				}`), nil
			}
			t.Fatalf("unexpected request host: %s", r.URL.Host)
			return nil, nil
		}),
	}

	src := NewArticSource(client, "TestAgent/1.0")
	date := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("ArticSource.Fetch(%v) error = %v", date, err)
	}
	if !sawAICUserAgent {
		t.Errorf("ArticSource did not send AIC-User-Agent header")
	}
	if item.SourceName != "Cleveland Museum of Art" {
		t.Errorf("item.SourceName = %q, want %q", item.SourceName, "Cleveland Museum of Art")
	}
	if item.Title != "Portrait of a Family Playing Music" {
		t.Errorf("item.Title = %q, want %q", item.Title, "Portrait of a Family Playing Music")
	}
	wantImg := "https://openaccess-cdn.clevelandart.org/1951.355/1951.355_web.jpg"
	if item.ImageURL != wantImg {
		t.Errorf("item.ImageURL = %q, want %q", item.ImageURL, wantImg)
	}
	if item.SourceURL != "https://clevelandart.org/art/1951.355" {
		t.Errorf("item.SourceURL = %q, want %q", item.SourceURL, "https://clevelandart.org/art/1951.355")
	}
}

func TestNASASource_FetchVideoAndFallback(t *testing.T) {
	calls := 0
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			if r.URL.Query().Get("date") != "" {
				return jsonResponse(http.StatusBadRequest, `{"msg":"Date must be between Jun 16, 1995 and today."}`), nil
			}
			return jsonResponse(http.StatusOK, `{
				"date": "2026-11-19",
				"title": "Auroras Dancing Over Iceland",
				"explanation": "Green curtains of solar particles shimmer across the Arctic sky.",
				"media_type": "video",
				"url": "https://www.youtube.com/embed/example",
				"thumbnail_url": "https://apod.nasa.gov/apod/image/thumb.jpg",
				"copyright": "Jane Astronomer"
			}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	if calls != 2 {
		t.Errorf("NASASource.Fetch(%v) HTTP call count = %d, want 2", date, calls)
	}
	if !item.IsVideo {
		t.Errorf("NASASource.Fetch(%v).IsVideo = %t, want true", date, item.IsVideo)
	}
	wantThumb := "https://apod.nasa.gov/apod/image/thumb.jpg"
	if item.ImageURL != wantThumb {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, wantThumb)
	}
	wantSourceURL := "https://apod.nasa.gov/apod/ap261119.html"
	if item.SourceURL != wantSourceURL {
		t.Errorf("NASASource.Fetch(%v).SourceURL = %q, want %q", date, item.SourceURL, wantSourceURL)
	}
}

func TestNASASource_ExtractsImageFromAPODPageFallback(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "apod.nasa.gov") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       io.NopCloser(strings.NewReader(`<html><body><a href="image/2611/nebula_full.jpg"><img src="image/2611/nebula_1024.jpg"></a></body></html>`)),
				}, nil
			}
			return jsonResponse(http.StatusOK, `{
				"date": "2026-11-20",
				"title": "Interactive Nebula",
				"explanation": "An interactive sky panorama.",
				"media_type": "other",
				"url": ""
			}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	want := "https://apod.nasa.gov/apod/image/2611/nebula_1024.jpg"
	if item.ImageURL != want {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, want)
	}
}

func TestNASASource_RejectsNASALogoAndScrapesAPODPage(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Host, "apod.nasa.gov") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       io.NopCloser(strings.NewReader(`<html><body><img src="https://www.nasa.gov/images/nasa_logo.png"><a href="image/2611/galaxy_hd.jpg"><img src="image/2611/galaxy_1024.jpg"></a></body></html>`)),
				}, nil
			}
			return jsonResponse(http.StatusOK, `{
				"date": "2026-11-20",
				"title": "Spiral Galaxy",
				"explanation": "A distant spiral galaxy.",
				"media_type": "image",
				"url": "https://www.nasa.gov/wp-content/uploads/nasa-logo.png"
			}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	want := "https://apod.nasa.gov/apod/image/2611/galaxy_1024.jpg"
	if item.ImageURL != want {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, want)
	}
}

func TestNASASource_EnrichesGenericTitleAndLogoFromAPODFeed(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/feed/apod-basic/") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/rss+xml"}},
					Body: io.NopCloser(strings.NewReader(`<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:apod="https://science.nasa.gov/apod/">
<channel>
	<item>
		<title>Supermoon Before Star Cluster</title>
		<link>https://science.nasa.gov/image-article/apod-2026-november-30-supermoon-before-star-cluster/</link>
		<pubDate>Mon, 30 Nov 2026 05:05:00 +0000</pubDate>
		<apod:hdurl>https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=3200&#038;h=4000&#038;fit=clip</apod:hdurl>
		<apod:copyright><![CDATA[<a href="https://example.com">Zubuyer Kaolin</a>]]></apod:copyright>
		<apod:alt>Bright blue stars above a nearly full Moon.</apod:alt>
	</item>
</channel>
</rss>`)),
				}, nil
			}
			return jsonResponse(http.StatusOK, `{
				"date": "2026-11-30",
				"title": "NASA Science",
				"explanation": "Sometimes, the Moon visits the Pleiades.",
				"media_type": "image",
				"url": "https://science.nasa.gov/wp-content/themes/nasa-child/assets/images/nasa-logo@2x.png",
				"hdurl": "https://science.nasa.gov/wp-content/themes/nasa-child/assets/images/nasa-logo@2x.png"
			}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	if item.Title != "Supermoon Before Star Cluster" {
		t.Errorf("NASASource.Fetch(%v).Title = %q, want %q", date, item.Title, "Supermoon Before Star Cluster")
	}
	wantImg := "https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=3200&h=4000&fit=clip"
	if item.ImageURL != wantImg {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, wantImg)
	}
	if item.Creator != "Zubuyer Kaolin" {
		t.Errorf("NASASource.Fetch(%v).Creator = %q, want %q", date, item.Creator, "Zubuyer Kaolin")
	}
	wantSource := "https://science.nasa.gov/image-article/apod-2026-november-30-supermoon-before-star-cluster/"
	if item.SourceURL != wantSource {
		t.Errorf("NASASource.Fetch(%v).SourceURL = %q, want %q", date, item.SourceURL, wantSource)
	}
}

func TestNASASource_PrefersCDSAPODImageOverMissionPromoCards(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/feed/apod-basic/") {
				return &http.Response{
					StatusCode: http.StatusNotFound,
					Header:     http.Header{"Content-Type": []string{"text/plain"}},
					Body:       io.NopCloser(strings.NewReader("not found")),
				}, nil
			}
			if strings.Contains(r.URL.Host, "apod.nasa.gov") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body: io.NopCloser(strings.NewReader(`<html><body>
						<nav><img src="https://assets.science.nasa.gov/dynamicimage/assets/science/missions/dragonfly/WACmosiac.jpg?w=1024" alt="Dragonfly"></nav>
						<main><figure><img src="https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=2048&amp;h=2048&amp;fit=clip" alt="Pleiades and Moon"></figure></main>
					</body></html>`)),
				}, nil
			}
			return jsonResponse(http.StatusOK, `{
				"date": "2026-11-30",
				"title": "Supermoon Before Star Cluster",
				"explanation": "Sometimes, the Moon visits the Pleiades.",
				"media_type": "image",
				"url": "https://science.nasa.gov/wp-content/themes/nasa-child/assets/images/nasa-logo@2x.png"
			}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	wantImg := "https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=2048&h=2048&fit=clip"
	if item.ImageURL != wantImg {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, wantImg)
	}
}

func TestNASASource_FallsBackToAPODFeedOnAPI500(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if strings.Contains(r.URL.Path, "/feed/apod-basic/") {
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/rss+xml"}},
					Body: io.NopCloser(strings.NewReader(`<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:apod="https://science.nasa.gov/apod/">
<channel>
	<item>
		<title>Supermoon Before Star Cluster</title>
		<link>https://science.nasa.gov/image-article/apod-2026-november-30-supermoon-before-star-cluster/</link>
		<pubDate>Mon, 30 Nov 2026 05:05:00 +0000</pubDate>
		<apod:hdurl>https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=3200&#038;h=4000&#038;fit=clip</apod:hdurl>
		<apod:copyright><![CDATA[<a href="https://example.com">Zubuyer Kaolin</a>]]></apod:copyright>
		<apod:alt>Bright blue stars above a nearly full Moon.</apod:alt>
		<apod:explanation><![CDATA[<strong>Explanation:</strong> Sometimes, the Moon visits the Pleiades.]]></apod:explanation>
	</item>
</channel>
</rss>`)),
				}, nil
			}
			return jsonResponse(http.StatusInternalServerError, `{"error":"internal server error"}`), nil
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	if item.Title != "Supermoon Before Star Cluster" {
		t.Errorf("NASASource.Fetch(%v).Title = %q, want %q", date, item.Title, "Supermoon Before Star Cluster")
	}
	if item.Summary != "Sometimes, the Moon visits the Pleiades." {
		t.Errorf("NASASource.Fetch(%v).Summary = %q, want %q", date, item.Summary, "Sometimes, the Moon visits the Pleiades.")
	}
	wantImg := "https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/BeaverMoon_Keolin_3200.jpg?w=3200&h=4000&fit=clip"
	if item.ImageURL != wantImg {
		t.Errorf("NASASource.Fetch(%v).ImageURL = %q, want %q", date, item.ImageURL, wantImg)
	}
}

func TestNASASource_RejectsUnsafeRSSLinkAndFallsBackToDefaultAPODPage(t *testing.T) {
	cases := []struct {
		name string
		link string
	}{
		{name: "loopback_http", link: "http://127.0.0.1:8080/ssrf-marker"},
		{name: "metadata_ip", link: "http://169.254.169.254/latest/meta-data/"},
		{name: "non_nasa_https", link: "https://evil.example/apod"},
		{name: "http_scheme_on_nasa", link: "http://apod.nasa.gov/apod/ap261130.html"},
		{name: "userinfo_smuggling", link: "https://apod.nasa.gov@evil.example/apod"},
		{name: "unexpected_port", link: "https://apod.nasa.gov:8443/apod/ap261130.html"},
		{name: "subdomain_spoof", link: "https://apod.nasa.gov.evil.example/apod"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var unsafeHits int
			var fallbackHits int
			client := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					switch {
					case strings.Contains(r.URL.Path, "/feed/apod-basic/"):
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"application/rss+xml"}},
							Body: io.NopCloser(strings.NewReader(`<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:apod="https://science.nasa.gov/apod/">
<channel>
	<item>
		<title>Supermoon Before Star Cluster</title>
		<link>` + tc.link + `</link>
		<pubDate>Mon, 30 Nov 2026 05:05:00 +0000</pubDate>
	</item>
</channel>
</rss>`)),
						}, nil
					case r.URL.String() == "https://apod.nasa.gov/apod/ap261130.html":
						fallbackHits++
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/html"}},
							Body:       io.NopCloser(strings.NewReader(`<html><body><img src="image/2611/safe_apod.jpg"></body></html>`)),
						}, nil
					case strings.Contains(r.URL.Host, "api.nasa.gov"):
						return jsonResponse(http.StatusOK, `{
							"date": "2026-11-30",
							"title": "Supermoon Before Star Cluster",
							"explanation": "Sometimes, the Moon visits the Pleiades.",
							"media_type": "other",
							"url": ""
						}`), nil
					default:
						unsafeHits++
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/html"}},
							Body:       io.NopCloser(strings.NewReader(`<html><body><img src="https://evil.example/leaked.jpg"></body></html>`)),
						}, nil
					}
				}),
			}

			src := NewNASASource(client, "TEST_KEY")
			date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
			item, err := src.Fetch(t.Context(), date)
			if err != nil {
				t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
			}
			if unsafeHits != 0 {
				t.Errorf("unsafe RSS link %q was fetched %d times, want 0", tc.link, unsafeHits)
			}
			if fallbackHits != 1 {
				t.Errorf("default APOD fallback page was fetched %d times, want 1", fallbackHits)
			}
			wantSource := "https://apod.nasa.gov/apod/ap261130.html"
			if item.SourceURL != wantSource {
				t.Errorf("item.SourceURL = %q, want %q", item.SourceURL, wantSource)
			}
			wantImg := "https://apod.nasa.gov/apod/image/2611/safe_apod.jpg"
			if item.ImageURL != wantImg {
				t.Errorf("item.ImageURL = %q, want %q", item.ImageURL, wantImg)
			}
		})
	}
}

func TestNASASource_BlocksRedirectsToDisallowedHosts(t *testing.T) {
	disallowedTargets := []struct {
		name     string
		location string
	}{
		{name: "loopback", location: "http://127.0.0.1:8080/ssrf-marker"},
		{name: "external_host", location: "https://evil.example/secret"},
		{name: "http_downgrade", location: "http://science.nasa.gov/apod/"},
		{name: "unexpected_port", location: "https://science.nasa.gov:8443/apod/"},
	}

	for _, tc := range disallowedTargets {
		t.Run(tc.name, func(t *testing.T) {
			var disallowedHits int
			client := &http.Client{
				Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
					switch {
					case strings.Contains(r.URL.Path, "/feed/apod-basic/"):
						return &http.Response{
							StatusCode: http.StatusNotFound,
							Body:       io.NopCloser(strings.NewReader("not found")),
						}, nil
					case r.URL.Host == "api.nasa.gov":
						return jsonResponse(http.StatusOK, `{
							"date": "2026-11-30",
							"title": "Redirect Test",
							"explanation": "Testing redirect protection.",
							"media_type": "other",
							"url": ""
						}`), nil
					case r.URL.Host == "apod.nasa.gov":
						return &http.Response{
							StatusCode: http.StatusFound,
							Header:     http.Header{"Location": []string{tc.location}},
							Body:       io.NopCloser(strings.NewReader("")),
							Request:    r,
						}, nil
					default:
						disallowedHits++
						return &http.Response{
							StatusCode: http.StatusOK,
							Header:     http.Header{"Content-Type": []string{"text/html"}},
							Body:       io.NopCloser(strings.NewReader(`<html><body><img src="https://evil.example/leaked.jpg"></body></html>`)),
						}, nil
					}
				}),
			}

			src := NewNASASource(client, "TEST_KEY")
			date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
			item, err := src.Fetch(t.Context(), date)
			if err != nil {
				t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
			}
			if disallowedHits != 0 {
				t.Errorf("redirect target %q was fetched %d times, want 0", tc.location, disallowedHits)
			}
			if item.ImageURL != "" {
				t.Errorf("item.ImageURL = %q, want empty string when redirect is blocked", item.ImageURL)
			}
		})
	}
}

func TestNASASource_AllowsRedirectBetweenAllowedNASAHostsAndScrapesSciencePage(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch {
			case strings.Contains(r.URL.Path, "/feed/apod-basic/"):
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"application/rss+xml"}},
					Body: io.NopCloser(strings.NewReader(`<?xml version="1.0" encoding="UTF-8" ?>
<rss version="2.0" xmlns:apod="https://science.nasa.gov/apod/">
<channel>
	<item>
		<title>Supermoon Before Star Cluster</title>
		<link>https://science.nasa.gov/image-article/apod-2026-november-30/</link>
		<pubDate>Mon, 30 Nov 2026 05:05:00 +0000</pubDate>
	</item>
</channel>
</rss>`)),
				}, nil
			case r.URL.Host == "api.nasa.gov":
				return jsonResponse(http.StatusOK, `{
					"date": "2026-11-30",
					"title": "Supermoon Before Star Cluster",
					"explanation": "Sometimes, the Moon visits the Pleiades.",
					"media_type": "other",
					"url": ""
				}`), nil
			case r.URL.String() == "https://science.nasa.gov/image-article/apod-2026-november-30/":
				return &http.Response{
					StatusCode: http.StatusMovedPermanently,
					Header:     http.Header{"Location": []string{"https://apod.nasa.gov/apod/ap261130.html"}},
					Body:       io.NopCloser(strings.NewReader("")),
					Request:    r,
				}, nil
			case r.URL.String() == "https://apod.nasa.gov/apod/ap261130.html":
				return &http.Response{
					StatusCode: http.StatusOK,
					Header:     http.Header{"Content-Type": []string{"text/html"}},
					Body:       io.NopCloser(strings.NewReader(`<html><body><img src="https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/moon.jpg"></body></html>`)),
				}, nil
			default:
				t.Fatalf("unexpected request URL: %s", r.URL.String())
				return nil, nil
			}
		}),
	}

	src := NewNASASource(client, "TEST_KEY")
	date := time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("NASASource.Fetch(%v) error = %v", date, err)
	}
	wantImg := "https://assets.science.nasa.gov/dynamicimage/assets/science/cds/apod/apod/2026/november/moon.jpg"
	if item.ImageURL != wantImg {
		t.Errorf("item.ImageURL = %q, want %q", item.ImageURL, wantImg)
	}
	wantSource := "https://science.nasa.gov/image-article/apod-2026-november-30/"
	if item.SourceURL != wantSource {
		t.Errorf("item.SourceURL = %q, want %q", item.SourceURL, wantSource)
	}
}

func TestSafeAPODDialContext_BlocksUnsafeIPsAndAllowsPublicIPs(t *testing.T) {
	disallowedIPs := []string{
		"127.0.0.1",
		"::1",
		"::ffff:127.0.0.1",
		"10.0.0.1",
		"172.16.0.1",
		"192.168.1.1",
		"169.254.169.254",
		"::ffff:169.254.169.254",
		"fe80::1",
		"fc00::1",
		"0.0.0.0",
		"::",
		"100.64.0.1",
	}

	for _, rawIP := range disallowedIPs {
		t.Run("reject_"+rawIP, func(t *testing.T) {
			dialCalled := false
			dialFn := safeAPODDialContext(
				func(_ context.Context, _, _ string) (net.Conn, error) {
					dialCalled = true
					return nil, errors.New("should not dial disallowed IP")
				},
				func(_ context.Context, _ string) ([]net.IPAddr, error) {
					return []net.IPAddr{{IP: net.ParseIP(rawIP)}}, nil
				},
			)
			if _, err := dialFn(t.Context(), "tcp", "apod.nasa.gov:443"); err == nil {
				t.Errorf("safeAPODDialContext allowed resolved IP %s, want error", rawIP)
			}
			if dialCalled {
				t.Errorf("baseDial was called for disallowed IP %s", rawIP)
			}
		})
	}

	t.Run("reject_mixed_public_and_private", func(t *testing.T) {
		dialCalled := false
		dialFn := safeAPODDialContext(
			func(_ context.Context, _, _ string) (net.Conn, error) {
				dialCalled = true
				return nil, nil
			},
			func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return []net.IPAddr{
					{IP: net.ParseIP("198.116.4.182")},
					{IP: net.ParseIP("127.0.0.1")},
				}, nil
			},
		)
		if _, err := dialFn(t.Context(), "tcp", "apod.nasa.gov:443"); err == nil {
			t.Errorf("safeAPODDialContext allowed mixed public/loopback DNS response, want error")
		}
		if dialCalled {
			t.Errorf("baseDial was called for mixed DNS response")
		}
	})

	t.Run("allow_public_ip_and_dial_resolved_literal", func(t *testing.T) {
		var dialedAddr string
		dialFn := safeAPODDialContext(
			func(_ context.Context, _, address string) (net.Conn, error) {
				dialedAddr = address
				c1, c2 := net.Pipe()
				_ = c2.Close()
				return c1, nil
			},
			func(_ context.Context, _ string) ([]net.IPAddr, error) {
				return []net.IPAddr{{IP: net.ParseIP("198.116.4.182")}}, nil
			},
		)
		conn, err := dialFn(t.Context(), "tcp", "apod.nasa.gov:443")
		if err != nil {
			t.Fatalf("safeAPODDialContext failed for public IP: %v", err)
		}
		_ = conn.Close()
		if dialedAddr != "198.116.4.182:443" {
			t.Errorf("baseDial address = %q, want %q", dialedAddr, "198.116.4.182:443")
		}
	})

	t.Run("safeAPODTransport_clones_http_transport_without_mutating", func(t *testing.T) {
		orig := &http.Transport{}
		wrapped := safeAPODTransport(orig)
		wrappedTr, ok := wrapped.(*http.Transport)
		if !ok {
			t.Fatalf("safeAPODTransport returned %T, want *http.Transport", wrapped)
		}
		if wrappedTr == orig {
			t.Errorf("safeAPODTransport returned original *http.Transport pointer instead of a clone")
		}
		if orig.DialContext != nil {
			t.Errorf("safeAPODTransport mutated original *http.Transport.DialContext")
		}
		if wrappedTr.DialContext == nil {
			t.Errorf("wrapped *http.Transport.DialContext is nil, want safe dialer")
		}
	})
}

func TestWikipediaSource_FetchFeaturedAndOnThisDay(t *testing.T) {
	client := &http.Client{
		Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if !strings.HasSuffix(r.URL.Path, "/2026/11/20") {
				t.Fatalf("WikipediaSource.Fetch request path = %q, want suffix %q", r.URL.Path, "/2026/11/20")
			}
			return jsonResponse(http.StatusOK, `{
				"tfa": {
					"normalizedtitle": "Antikythera mechanism",
					"description": "Ancient Greek hand-powered orrery",
					"extract": "The Antikythera mechanism is an ancient Greek hand-powered model of the Solar System.",
					"thumbnail": {"source": "https://upload.wikimedia.org/thumb.jpg"},
					"content_urls": {"desktop": {"page": "https://en.wikipedia.org/wiki/Antikythera_mechanism"}}
				},
				"onthisday": [
					{"year": 1998, "text": "Zarya, the first module of the International Space Station, was launched."},
					{"year": 1945, "text": "The Nuremberg trials began."}
				]
			}`), nil
		}),
	}

	src := NewWikipediaSource(client, "TestAgent/1.0")
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	item, err := src.Fetch(t.Context(), date)
	if err != nil {
		t.Fatalf("WikipediaSource.Fetch(%v) error = %v", date, err)
	}
	if item.Title != "Antikythera mechanism" {
		t.Errorf("WikipediaSource.Fetch(%v).Title = %q, want %q", date, item.Title, "Antikythera mechanism")
	}
	if len(item.Highlights) != 2 {
		t.Errorf("len(WikipediaSource.Fetch(%v).Highlights) = %d, want 2", date, len(item.Highlights))
	}
}

func TestRegistry_FetchAllPreservesOrderAndSentinelError(t *testing.T) {
	reg := NewRegistryFromSources(
		stubSource{pillar: model.PillarArt, title: "Art"},
		stubSource{pillar: model.PillarSpace, title: "Space"},
		stubSource{pillar: model.PillarHistory, title: "History"},
	)

	now := time.Now()
	items, err := reg.FetchAll(t.Context(), now)
	if err != nil {
		t.Fatalf("Registry.FetchAll(%v) error = %v", now, err)
	}
	if len(items) != 3 {
		t.Fatalf("len(Registry.FetchAll(%v)) = %d, want 3", now, len(items))
	}
	if items[0].Pillar != model.PillarArt || items[1].Pillar != model.PillarSpace || items[2].Pillar != model.PillarHistory {
		t.Errorf("Registry.FetchAll(%v) pillars = [%q, %q, %q], want [art, space, history]", now, items[0].Pillar, items[1].Pillar, items[2].Pillar)
	}

	if _, err := reg.FetchOne(t.Context(), model.Pillar("unknown"), now); !errors.Is(err, ErrUnknownPillar) {
		t.Errorf("Registry.FetchOne(%q) error = %v, want %v", "unknown", err, ErrUnknownPillar)
	}
}

type stubSource struct {
	pillar model.Pillar
	title  string
}

func (s stubSource) Pillar() model.Pillar { return s.pillar }
func (s stubSource) Fetch(_ context.Context, _ time.Time) (model.SourceItem, error) {
	return model.SourceItem{Pillar: s.pillar, Title: s.title, SourceURL: "https://example.com"}, nil
}
