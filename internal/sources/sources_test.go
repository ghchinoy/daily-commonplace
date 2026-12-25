package sources

import (
	"context"
	"errors"
	"io"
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

func TestNASASource_FallbackRequestCounts(t *testing.T) {
	t.Run("api_500_and_rss_date_miss_makes_only_2_requests", func(t *testing.T) {
		var apiCalls, rssCalls int
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if strings.Contains(r.URL.Path, "/feed/apod-basic/") {
					rssCalls++
					return &http.Response{
						StatusCode: http.StatusOK,
						Header:     http.Header{"Content-Type": []string{"application/rss+xml"}},
						Body: io.NopCloser(strings.NewReader(`<?xml version="1.0" encoding="UTF-8"?>
<rss version="2.0" xmlns:apod="https://science.nasa.gov/apod/">
<channel>
	<item>
		<title>Latest Fallback Nebula</title>
		<link>https://science.nasa.gov/apod/latest/</link>
		<pubDate>Sun, 29 Nov 2026 05:05:00 +0000</pubDate>
		<apod:hdurl>https://assets.science.nasa.gov/cds/apod/latest.jpg</apod:hdurl>
		<apod:explanation>Latest nebula explanation.</apod:explanation>
	</item>
</channel>
</rss>`)),
					}, nil
				}
				apiCalls++
				return jsonResponse(http.StatusInternalServerError, `{"error":"down"}`), nil
			}),
		}

		src := NewNASASource(client, "TEST_KEY")
		item, err := src.Fetch(t.Context(), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("Fetch() error = %v", err)
		}
		if item.Title != "Latest Fallback Nebula" {
			t.Errorf("Title = %q, want %q", item.Title, "Latest Fallback Nebula")
		}
		if apiCalls != 1 {
			t.Errorf("API calls = %d, want 1 (skip undated retry on HTTP 500)", apiCalls)
		}
		if rssCalls != 1 {
			t.Errorf("RSS calls = %d, want 1 (parse feed once on date miss)", rssCalls)
		}
	})

	t.Run("api_404_retries_undated_endpoint", func(t *testing.T) {
		var apiCalls int
		client := &http.Client{
			Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				apiCalls++
				if r.URL.Query().Get("date") != "" {
					return jsonResponse(http.StatusNotFound, `{"msg":"No data available for date"}`), nil
				}
				return jsonResponse(http.StatusOK, `{
					"date": "2026-11-29",
					"title": "Undated Latest APOD",
					"explanation": "Published yesterday.",
					"media_type": "image",
					"url": "https://apod.nasa.gov/apod/image/2611/latest.jpg"
				}`), nil
			}),
		}

		src := NewNASASource(client, "TEST_KEY")
		item, err := src.Fetch(t.Context(), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
		if err != nil {
			t.Fatalf("Fetch() error = %v", err)
		}
		if item.Title != "Undated Latest APOD" {
			t.Errorf("Title = %q, want %q", item.Title, "Undated Latest APOD")
		}
		if apiCalls != 2 {
			t.Errorf("API calls = %d, want 2 (dated 404 then undated retry)", apiCalls)
		}
	})
}

func TestNASASource_RedactsAPIKeyFromTransportError(t *testing.T) {
	const secretKey = "NASA_SECRET_TOKEN_98765"
	client := &http.Client{
		Transport: roundTripFunc(func(_ *http.Request) (*http.Response, error) {
			return nil, errors.New("dial tcp: i/o timeout")
		}),
	}
	src := NewNASASource(client, secretKey)
	_, err := src.Fetch(t.Context(), time.Date(2026, 11, 30, 0, 0, 0, 0, time.UTC))
	if err == nil {
		t.Fatal("Fetch() succeeded, want transport error")
	}
	if strings.Contains(err.Error(), secretKey) || strings.Contains(err.Error(), "api_key=") {
		t.Errorf("Fetch() error leaked NASA API key: %v", err)
	}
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

func TestImageAltNormalization_ArticAndCleveland(t *testing.T) {
	t.Run("preserves rich visual description", func(t *testing.T) {
		item := buildArticSourceItem("2026-11-20", "https://www.artic.edu/iiif/2", articArtwork{
			ID:            27992,
			Title:         "A Sunday on La Grande Jatte",
			ArtistDisplay: "Georges Seurat\nFrench, 1859-1891",
			DateDisplay:   "1884/86",
			MediumDisplay: "Oil on canvas",
			ImageID:       "abc",
			Thumbnail: &struct {
				AltText string `json:"alt_text"`
			}{AltText: "Pointillist painting of Parisians relaxing by the Seine"},
		})
		want := "Pointillist painting of Parisians relaxing by the Seine"
		if item.ImageAlt != want {
			t.Errorf("ImageAlt = %q, want %q", item.ImageAlt, want)
		}
	})

	t.Run("enriches generic medium-only alt text with title and creator", func(t *testing.T) {
		item := buildArticSourceItem("2026-11-20", "https://www.artic.edu/iiif/2", articArtwork{
			ID:            111628,
			Title:         "Nighthawks",
			ArtistDisplay: "Edward Hopper\nAmerican, 1882-1967",
			DateDisplay:   "1942",
			MediumDisplay: "Oil on canvas",
			ImageID:       "abc",
			Thumbnail: &struct {
				AltText string `json:"alt_text"`
			}{AltText: "A work made of oil on canvas."},
		})
		want := "Nighthawks by Edward Hopper (Oil on canvas)"
		if item.ImageAlt != want {
			t.Errorf("ImageAlt = %q, want %q", item.ImageAlt, want)
		}
	})

	t.Run("uses empty alt when source alt duplicates caption verbatim", func(t *testing.T) {
		art := articArtwork{
			ID:            1,
			Title:         "Study in Blue",
			ArtistDisplay: "Jane Artist",
			DateDisplay:   "1901",
			ImageID:       "abc",
		}
		caption := buildArticCaption(art, "Jane Artist")
		art.Thumbnail = &struct {
			AltText string `json:"alt_text"`
		}{AltText: caption}

		item := buildArticSourceItem("2026-11-20", "https://www.artic.edu/iiif/2", art)
		if item.ImageAlt != "" {
			t.Errorf("ImageAlt = %q, want empty string when duplicating caption", item.ImageAlt)
		}
	})

	t.Run("cleveland fallback enriches alt text with creator and technique", func(t *testing.T) {
		item := buildClevelandSourceItem("2026-12-01", clevelandArtwork{
			ID:           128391,
			Title:        "Portrait of a Family Playing Music",
			CreationDate: "1663",
			Technique:    "oil on canvas",
			Creators: []struct {
				Description string `json:"description"`
			}{{Description: "Pieter de Hooch (Dutch, 1629–1684)"}},
			Images: &struct {
				Web *struct {
					URL string `json:"url"`
				} `json:"web"`
			}{Web: &struct {
				URL string `json:"url"`
			}{URL: "https://openaccess-cdn.clevelandart.org/1951.355/1951.355_web.jpg"}},
		})
		want := "Portrait of a Family Playing Music by Pieter de Hooch (Dutch, 1629–1684) (oil on canvas)"
		if item.ImageAlt != want {
			t.Errorf("ImageAlt = %q, want %q", item.ImageAlt, want)
		}
	})
}

func TestImageAltNormalization_NASAAndWikipedia(t *testing.T) {
	t.Run("nasa preserves descriptive RSS alt text", func(t *testing.T) {
		got := normalizeNASAAlt(
			"Bright blue stars above a nearly full Moon.",
			"Supermoon Before Star Cluster",
			"Supermoon Before Star Cluster — Credit: Zubuyer Kaolin (NASA APOD)",
			false,
		)
		want := "Bright blue stars above a nearly full Moon."
		if got != want {
			t.Errorf("normalizeNASAAlt() = %q, want %q", got, want)
		}
	})

	t.Run("nasa video uses descriptive thumbnail alt text", func(t *testing.T) {
		got := normalizeNASAAlt(
			"",
			"Auroras Dancing Over Iceland",
			"Auroras Dancing Over Iceland — Credit: Jane Astronomer (NASA APOD)",
			true,
		)
		want := "Video thumbnail for Auroras Dancing Over Iceland"
		if got != want {
			t.Errorf("normalizeNASAAlt(video) = %q, want %q", got, want)
		}
	})

	t.Run("nasa image without distinct alt returns empty when caption covers title", func(t *testing.T) {
		got := normalizeNASAAlt(
			"Spiral Galaxy",
			"Spiral Galaxy",
			"Spiral Galaxy — NASA Astronomy Picture of the Day",
			false,
		)
		if got != "" {
			t.Errorf("normalizeNASAAlt(image) = %q, want empty string", got)
		}
	})

	t.Run("wikipedia returns empty alt when caption conveys title and description", func(t *testing.T) {
		got := normalizeWikipediaAlt(
			"https://upload.wikimedia.org/thumb.jpg",
			"Antikythera mechanism",
			"Ancient Greek hand-powered orrery",
			"Antikythera mechanism: Ancient Greek hand-powered orrery (Wikipedia)",
		)
		if got != "" {
			t.Errorf("normalizeWikipediaAlt() = %q, want empty string", got)
		}
	})
}
