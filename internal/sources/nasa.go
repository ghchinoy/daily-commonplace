package sources

import (
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"html"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
)

const (
	defaultNASABaseURL = "https://api.nasa.gov/planetary/apod"
	defaultAPODFeedURL = "https://science.nasa.gov/feed/apod-basic/"
	apodWebBaseURL     = "https://apod.nasa.gov/apod/"
	maxAPODRedirects   = 10
)

var (
	youtubeIDRe = regexp.MustCompile(`(?:youtube\.com/(?:embed/|watch\?v=)|youtu\.be/)([A-Za-z0-9_-]{11})`)
	apodImgRe   = regexp.MustCompile(`(?i)<img[^>]+src=["']([^"']+)["']`)
	apodLinkRe  = regexp.MustCompile(`(?i)<a[^>]+href=["'](image/[^"']+\.(?:jpg|jpeg|png|gif|webp))["']`)
	ogImageRe   = regexp.MustCompile(`(?i)<meta[^>]+property=["']og:image["'][^>]+content=["']([^"']+)["']`)

	allowedAPODHosts = map[string]struct{}{
		"apod.nasa.gov":    {},
		"science.nasa.gov": {},
	}
	cgnatPrefix = netip.MustParsePrefix("100.64.0.0/10")
)

// NASASource fetches NASA's Astronomy Picture of the Day (APOD).
type NASASource struct {
	Client  *http.Client
	BaseURL string
	FeedURL string
	APIKey  string
}

// NewNASASource creates a new NASA APOD source client.
func NewNASASource(client *http.Client, apiKey string) *NASASource {
	if strings.TrimSpace(apiKey) == "" {
		apiKey = "DEMO_KEY"
	}
	return &NASASource{
		Client:  client,
		BaseURL: defaultNASABaseURL,
		FeedURL: defaultAPODFeedURL,
		APIKey:  apiKey,
	}
}

// Pillar returns model.PillarSpace.
func (n *NASASource) Pillar() model.Pillar {
	return model.PillarSpace
}

type nasaAPODResponse struct {
	Date           string `json:"date"`
	Title          string `json:"title"`
	Explanation    string `json:"explanation"`
	URL            string `json:"url"`
	HDURL          string `json:"hdurl"`
	MediaType      string `json:"media_type"`
	ThumbnailURL   string `json:"thumbnail_url"`
	Copyright      string `json:"copyright"`
	ServiceVersion string `json:"service_version"`
}

// Fetch retrieves NASA's Astronomy Picture of the Day for date, falling back
// to the latest available APOD and scraping the APOD page if needed.
func (n *NASASource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	dateStr := date.Format("2006-01-02")
	apod, err := n.fetchAPOD(ctx, dateStr)
	if err != nil {
		// If the requested date isn't published yet (e.g. timezone ahead of US Eastern),
		// fall back to the latest available APOD.
		apod, err = n.fetchAPOD(ctx, "")
		if err != nil {
			// When api.nasa.gov/planetary/apod is unavailable (e.g. HTTP 500),
			// fall back directly to NASA's official apod-basic RSS feed.
			if item, ok := n.fetchFromAPODFeed(ctx, dateStr); ok {
				return item, nil
			}
			return model.SourceItem{}, err
		}
	}

	effectiveDate := apod.Date
	if effectiveDate == "" {
		effectiveDate = dateStr
	}

	sourceURL := apodWebBaseURL + "astropix.html"
	if parsed, parseErr := time.Parse("2006-01-02", effectiveDate); parseErr == nil {
		sourceURL = fmt.Sprintf("%sap%s.html", apodWebBaseURL, parsed.Format("060102"))
	}

	isVideo, imageURL, videoURL := resolveAPODMedia(apod)
	title := strings.TrimSpace(apod.Title)
	creator := strings.TrimSpace(strings.ReplaceAll(apod.Copyright, "\n", " "))
	imageAlt := title

	// NASA's legacy api.nasa.gov/planetary/apod endpoint occasionally returns a
	// generic "NASA Science" title and a default NASA logo asset instead of the
	// daily APOD image. Enrich missing/generic fields from NASA's official
	// apod-basic RSS feed first, then fall back to scraping the APOD web page.
	if imageURL == "" || isGenericAPODTitle(title) {
		if entry, ok := n.fetchAPODFeedEntry(ctx, effectiveDate); ok {
			if isGenericAPODTitle(title) && entry.Title != "" {
				title = entry.Title
			}
			if imageURL == "" && entry.ImageURL != "" {
				imageURL = entry.ImageURL
			}
			if creator == "" && entry.Credit != "" {
				creator = entry.Credit
			}
			if entry.Link != "" {
				sourceURL = entry.Link
			}
			if entry.Alt != "" {
				imageAlt = entry.Alt
			} else if isGenericAPODTitle(imageAlt) && title != "" {
				imageAlt = title
			}
		}
	}

	if imageURL == "" {
		if pageImg := n.extractAPODPageImage(ctx, sourceURL); pageImg != "" {
			imageURL = pageImg
		}
	}

	caption := fmt.Sprintf("%s — NASA Astronomy Picture of the Day", title)
	if creator != "" {
		caption = fmt.Sprintf("%s — Credit: %s (NASA APOD)", title, creator)
	}

	meta := map[string]string{
		"media_type": apod.MediaType,
		"apod_date":  effectiveDate,
		"api_url":    apod.URL,
	}
	if apod.HDURL != "" {
		meta["hd_url"] = apod.HDURL
	}

	return model.SourceItem{
		Pillar:       model.PillarSpace,
		PillarLabel:  "Space & Science",
		SourceName:   "NASA Astronomy Picture of the Day",
		Date:         effectiveDate,
		Title:        title,
		Creator:      creator,
		Year:         effectiveDate,
		Summary:      strings.TrimSpace(apod.Explanation),
		ImageURL:     imageURL,
		ImageAlt:     imageAlt,
		ImageCaption: caption,
		IsVideo:      isVideo,
		VideoURL:     videoURL,
		SourceURL:    sourceURL,
		Metadata:     meta,
	}, nil
}

func resolveAPODMedia(apod nasaAPODResponse) (isVideo bool, imageURL, videoURL string) {
	if strings.EqualFold(apod.MediaType, "video") {
		videoURL = strings.TrimSpace(apod.URL)
		if isUsableAPODImage(apod.ThumbnailURL) {
			return true, strings.TrimSpace(apod.ThumbnailURL), videoURL
		}
		return true, youtubeThumb(videoURL), videoURL
	}
	for _, candidate := range []string{apod.URL, apod.HDURL, apod.ThumbnailURL} {
		if isUsableAPODImage(candidate) {
			return false, strings.TrimSpace(candidate), ""
		}
	}
	return false, "", ""
}

func (n *NASASource) fetchAPOD(ctx context.Context, dateStr string) (nasaAPODResponse, error) {
	baseURL := n.BaseURL
	if baseURL == "" {
		baseURL = defaultNASABaseURL
	}

	params := url.Values{}
	params.Set("api_key", n.APIKey)
	params.Set("thumbs", "true")
	if dateStr != "" {
		params.Set("date", dateStr)
	}

	endpoint := fmt.Sprintf("%s?%s", strings.TrimRight(baseURL, "/"), params.Encode())
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
	if err != nil {
		return nasaAPODResponse{}, err
	}
	req.Header.Set("Accept", "application/json")

	resp, err := n.Client.Do(req)
	if err != nil {
		return nasaAPODResponse{}, fmt.Errorf("nasa apod request: %w", err)
	}
	defer func() {
		_ = resp.Body.Close()
	}()

	if resp.StatusCode != http.StatusOK {
		return nasaAPODResponse{}, fmt.Errorf("nasa apod returned status %d", resp.StatusCode)
	}

	var payload nasaAPODResponse
	if err := json.NewDecoder(resp.Body).Decode(&payload); err != nil {
		return nasaAPODResponse{}, fmt.Errorf("decode nasa apod response: %w", err)
	}
	if strings.TrimSpace(payload.Title) == "" {
		return nasaAPODResponse{}, fmt.Errorf("nasa apod returned empty title")
	}
	return payload, nil
}

type apodFeedRSS struct {
	Channel struct {
		Items []apodFeedItem `xml:"item"`
	} `xml:"channel"`
}

type apodFeedItem struct {
	Title       string `xml:"title"`
	Link        string `xml:"link"`
	PubDate     string `xml:"pubDate"`
	HDURL       string `xml:"https://science.nasa.gov/apod/ hdurl"`
	Credit      string `xml:"https://science.nasa.gov/apod/ credit"`
	Copyright   string `xml:"https://science.nasa.gov/apod/ copyright"`
	Alt         string `xml:"https://science.nasa.gov/apod/ alt"`
	Explanation string `xml:"https://science.nasa.gov/apod/ explanation"`
}

type apodFeedEntry struct {
	Date        string
	Title       string
	Link        string
	ImageURL    string
	Credit      string
	Alt         string
	Explanation string
}

func (n *NASASource) fetchFromAPODFeed(ctx context.Context, targetDate string) (model.SourceItem, bool) {
	entry, ok := n.fetchAPODFeedEntry(ctx, targetDate)
	if !ok {
		entry, ok = n.fetchAPODFeedEntry(ctx, "")
	}
	if !ok || entry.Title == "" {
		return model.SourceItem{}, false
	}
	effectiveDate := entry.Date
	if effectiveDate == "" {
		effectiveDate = targetDate
	}
	sourceURL := entry.Link
	if sourceURL == "" {
		sourceURL = "https://science.nasa.gov/apod/"
	}
	imageAlt := entry.Alt
	if imageAlt == "" {
		imageAlt = entry.Title
	}
	caption := fmt.Sprintf("%s — NASA Astronomy Picture of the Day", entry.Title)
	if entry.Credit != "" {
		caption = fmt.Sprintf("%s — Credit: %s (NASA APOD)", entry.Title, entry.Credit)
	}
	return model.SourceItem{
		Pillar:       model.PillarSpace,
		PillarLabel:  "Space & Science",
		SourceName:   "NASA Astronomy Picture of the Day",
		Date:         effectiveDate,
		Title:        entry.Title,
		Creator:      entry.Credit,
		Year:         effectiveDate,
		Summary:      entry.Explanation,
		ImageURL:     entry.ImageURL,
		ImageAlt:     imageAlt,
		ImageCaption: caption,
		SourceURL:    sourceURL,
		Metadata: map[string]string{
			"media_type": "image",
			"apod_date":  effectiveDate,
			"source":     "apod-basic-rss",
		},
	}, true
}

func (n *NASASource) fetchAPODFeedEntry(ctx context.Context, targetDate string) (apodFeedEntry, bool) {
	feedURL := n.FeedURL
	if feedURL == "" {
		feedURL = defaultAPODFeedURL
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, feedURL, nil)
	if err != nil {
		return apodFeedEntry{}, false
	}
	req.Header.Set("Accept", "application/rss+xml, application/xml, text/xml")

	resp, err := n.Client.Do(req)
	if err != nil {
		return apodFeedEntry{}, false
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return apodFeedEntry{}, false
	}

	var rss apodFeedRSS
	if err := xml.NewDecoder(io.LimitReader(resp.Body, 512<<10)).Decode(&rss); err != nil {
		return apodFeedEntry{}, false
	}
	for _, item := range rss.Channel.Items {
		if targetDate != "" && !apodPubDateMatches(item.PubDate, targetDate) {
			continue
		}
		return buildAPODFeedEntry(item), true
	}
	return apodFeedEntry{}, false
}

func parseAPODPubDate(pubDate string) string {
	pubDate = strings.TrimSpace(pubDate)
	for _, layout := range []string{time.RFC1123Z, time.RFC1123, time.RFC3339} {
		if parsed, err := time.Parse(layout, pubDate); err == nil {
			return parsed.UTC().Format("2006-01-02")
		}
	}
	return ""
}

func apodPubDateMatches(pubDate, targetDate string) bool {
	return parseAPODPubDate(pubDate) == targetDate
}

func buildAPODFeedEntry(item apodFeedItem) apodFeedEntry {
	img := html.UnescapeString(strings.TrimSpace(item.HDURL))
	if !isUsableAPODImage(img) {
		img = ""
	}
	credit := cleanInlineHTML(item.Copyright)
	if credit == "" {
		credit = cleanInlineHTML(item.Credit)
	}
	explanation := cleanInlineHTML(item.Explanation)
	explanation = strings.TrimSpace(strings.TrimPrefix(explanation, "Explanation:"))
	link := strings.TrimSpace(item.Link)
	if !isAllowedAPODPageURL(link) {
		link = ""
	}
	return apodFeedEntry{
		Date:        parseAPODPubDate(item.PubDate),
		Title:       strings.TrimSpace(html.UnescapeString(item.Title)),
		Link:        link,
		ImageURL:    img,
		Credit:      credit,
		Alt:         strings.TrimSpace(html.UnescapeString(item.Alt)),
		Explanation: explanation,
	}
}

func cleanInlineHTML(raw string) string {
	stripped := htmlTagRe.ReplaceAllString(raw, " ")
	return strings.Join(strings.Fields(html.UnescapeString(stripped)), " ")
}

func isGenericAPODTitle(title string) bool {
	t := strings.ToLower(strings.TrimSpace(title))
	return t == "" || t == "nasa science" || t == "apod - nasa science" || t == "astronomy picture of the day"
}

func (n *NASASource) extractAPODPageImage(ctx context.Context, pageURL string) string {
	pageURL = strings.TrimSpace(pageURL)
	if !isAllowedAPODPageURL(pageURL) {
		return ""
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, pageURL, nil)
	if err != nil {
		return ""
	}
	resp, err := n.apodScrapeClient().Do(req)
	if err != nil {
		return ""
	}
	defer func() {
		_ = resp.Body.Close()
	}()
	if resp.StatusCode != http.StatusOK {
		return ""
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, 512<<10))
	if err != nil {
		return ""
	}

	// First pass: prefer APOD-specific image URLs (/cds/apod/ or /apod/image/) so
	// unrelated NASA Science navigation/promo cards are never selected.
	for _, re := range []*regexp.Regexp{apodImgRe, apodLinkRe} {
		if resolved := findFirstMatchingAPODImage(re, body, isPreferredAPODPath); resolved != "" {
			return resolved
		}
	}
	// Second pass: fall back to any usable image or og:image on legacy/minimal pages.
	for _, re := range []*regexp.Regexp{apodImgRe, apodLinkRe, ogImageRe} {
		if resolved := findFirstMatchingAPODImage(re, body, nil); resolved != "" {
			return resolved
		}
	}
	return ""
}

func findFirstMatchingAPODImage(re *regexp.Regexp, body []byte, filter func(string) bool) string {
	for _, match := range re.FindAllSubmatch(body, -1) {
		if len(match) < 2 {
			continue
		}
		raw := html.UnescapeString(string(match[1]))
		resolved := resolveAPODURL(raw)
		if !isUsableAPODImage(resolved) {
			continue
		}
		if filter != nil && !filter(resolved) {
			continue
		}
		return resolved
	}
	return ""
}

func isPreferredAPODPath(raw string) bool {
	u := strings.ToLower(raw)
	return strings.Contains(u, "/cds/apod/") || strings.Contains(u, "/apod/image/")
}

func resolveAPODURL(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if strings.HasPrefix(raw, "http://") || strings.HasPrefix(raw, "https://") {
		return raw
	}
	if strings.HasPrefix(raw, "//") {
		return "https:" + raw
	}
	if strings.HasPrefix(raw, "/") {
		return "https://apod.nasa.gov" + raw
	}
	return apodWebBaseURL + strings.TrimLeft(raw, "/")
}

func youtubeThumb(rawURL string) string {
	m := youtubeIDRe.FindStringSubmatch(rawURL)
	if len(m) < 2 {
		return ""
	}
	return fmt.Sprintf("https://img.youtube.com/vi/%s/hqdefault.jpg", m[1])
}

func isUsableAPODImage(raw string) bool {
	if !looksLikeImageURL(raw) {
		return false
	}
	return !isPlaceholderNASAImage(raw)
}

func isPlaceholderNASAImage(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	for _, bad := range []string{
		"nasa_logo",
		"nasa-logo",
		"meatball",
		"apod.gif",
		"favicon",
		"placeholder",
		"default-image",
		"site-logo",
		"/themes/nasa/",
		"/assets/images/logo",
	} {
		if strings.Contains(u, bad) {
			return true
		}
	}
	// If it's a generic nasa.gov asset (not apod.nasa.gov/apod/image/ and not YouTube/Vimeo/Wikimedia),
	// reject logo-like filenames.
	if strings.Contains(u, "logo") && strings.Contains(u, "nasa.gov") {
		return true
	}
	return false
}

func looksLikeImageURL(raw string) bool {
	u := strings.ToLower(strings.TrimSpace(raw))
	if u == "" {
		return false
	}
	if idx := strings.IndexByte(u, '?'); idx >= 0 {
		u = u[:idx]
	}
	for _, ext := range []string{".jpg", ".jpeg", ".png", ".gif", ".webp"} {
		if strings.HasSuffix(u, ext) {
			return true
		}
	}
	return false
}

func isAllowedAPODPageURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}
	u, err := url.Parse(raw)
	if err != nil {
		return false
	}
	return isAllowedAPODURL(u)
}

func isAllowedAPODURL(u *url.URL) bool {
	if u == nil || !strings.EqualFold(u.Scheme, "https") {
		return false
	}
	if u.Opaque != "" || u.User != nil || strings.HasSuffix(u.Host, ":") {
		return false
	}
	port := u.Port()
	if port != "" && port != "443" {
		return false
	}
	_, allowed := allowedAPODHosts[strings.ToLower(u.Hostname())]
	return allowed
}

func (n *NASASource) apodScrapeClient() *http.Client {
	var base http.Client
	if n.Client != nil {
		base = *n.Client
	}
	prevCheckRedirect := base.CheckRedirect
	base.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= maxAPODRedirects {
			return fmt.Errorf("stopped after %d redirects", maxAPODRedirects)
		}
		if !isAllowedAPODURL(req.URL) {
			return fmt.Errorf("disallowed APOD redirect target: %s", req.URL.Redacted())
		}
		if prevCheckRedirect != nil {
			return prevCheckRedirect(req, via)
		}
		return nil
	}
	base.Transport = safeAPODTransport(base.Transport)
	return &base
}

func safeAPODTransport(rt http.RoundTripper) http.RoundTripper {
	var tr *http.Transport
	switch t := rt.(type) {
	case nil:
		if dt, ok := http.DefaultTransport.(*http.Transport); ok {
			tr = dt.Clone()
		} else {
			tr = &http.Transport{}
		}
	case *http.Transport:
		tr = t.Clone()
	default:
		// Preserve custom RoundTripper mocks (e.g. unit tests) without network access.
		return rt
	}
	baseDial := tr.DialContext
	if baseDial == nil {
		baseDial = (&net.Dialer{Timeout: 30 * time.Second, KeepAlive: 30 * time.Second}).DialContext
	}
	tr.DialContext = safeAPODDialContext(baseDial, net.DefaultResolver.LookupIPAddr)
	return tr
}

type dialContextFunc func(ctx context.Context, network, address string) (net.Conn, error)
type lookupIPAddrFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

func safeAPODDialContext(baseDial dialContextFunc, lookupIP lookupIPAddrFunc) dialContextFunc {
	return func(ctx context.Context, network, address string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(address)
		if err != nil {
			return nil, fmt.Errorf("invalid APOD dial address %q: %w", address, err)
		}
		ips, err := resolveAllowedAPODIPs(ctx, host, lookupIP)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			conn, dialErr := baseDial(ctx, network, net.JoinHostPort(ip.String(), port))
			if dialErr == nil {
				return conn, nil
			}
			lastErr = dialErr
		}
		return nil, lastErr
	}
}

func resolveAllowedAPODIPs(ctx context.Context, host string, lookupIP lookupIPAddrFunc) ([]net.IPAddr, error) {
	if ip := net.ParseIP(host); ip != nil {
		if isDisallowedAPODIP(ip) {
			return nil, fmt.Errorf("disallowed APOD target IP: %s", ip)
		}
		return []net.IPAddr{{IP: ip}}, nil
	}
	ips, err := lookupIP(ctx, host)
	if err != nil {
		return nil, err
	}
	if len(ips) == 0 {
		return nil, errors.New("no IP addresses resolved for APOD host")
	}
	for _, ipAddr := range ips {
		if isDisallowedAPODIP(ipAddr.IP) {
			return nil, fmt.Errorf("disallowed APOD resolved IP %s for host %s", ipAddr.IP, host)
		}
	}
	return ips, nil
}

func isDisallowedAPODIP(ip net.IP) bool {
	addr, ok := netip.AddrFromSlice(ip)
	if !ok {
		return true
	}
	addr = addr.Unmap()
	if !addr.IsValid() || !addr.IsGlobalUnicast() {
		return true
	}
	return addr.IsLoopback() ||
		addr.IsPrivate() ||
		addr.IsLinkLocalUnicast() ||
		addr.IsLinkLocalMulticast() ||
		addr.IsMulticast() ||
		addr.IsUnspecified() ||
		cgnatPrefix.Contains(addr)
}
