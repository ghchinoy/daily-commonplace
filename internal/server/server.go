// Package server exposes HTTP endpoints for previewing, inspecting, and sending
// newsletter editions.
package server

import (
	"context"
	"crypto/subtle"
	"encoding/json"
	"errors"
	"fmt"
	"html"
	"io"
	"log/slog"
	"mime"
	"net"
	"net/http"
	"os"
	"strings"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/service"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

// Server wraps the HTTP handlers for querying, previewing, and sending the newsletter.
type Server struct {
	Service *service.NewsletterService
	Logger  *slog.Logger
}

// New creates a new HTTP Server.
func New(svc *service.NewsletterService, logger *slog.Logger) *Server {
	if logger == nil {
		logger = slog.Default()
	}
	return &Server{
		Service: svc,
		Logger:  logger,
	}
}

// Handler returns the configured http.Handler with all routes registered.
func (s *Server) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("GET /{$}", s.handlePreviewHTML)
	mux.HandleFunc("GET /text", s.handlePreviewText)
	mux.HandleFunc("GET /api/newsletter", s.handleNewsletterJSON)
	mux.HandleFunc("GET /api/sources/{pillar}", s.handleSourceJSON)
	mux.HandleFunc("POST /send", s.handleSend)
	mux.HandleFunc("GET /healthz", s.handleHealth)
	cop := http.NewCrossOriginProtection()
	return s.loggingMiddleware(securityHeadersMiddleware(cop.Handler(mux)))
}

func securityHeadersMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'none'")
		next.ServeHTTP(w, r)
	})
}

func (s *Server) handlePreviewHTML(w http.ResponseWriter, r *http.Request) {
	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	refresh := parseBoolQuery(r, "refresh")

	entry, err := s.Service.FetchEdition(r.Context(), date, refresh)
	if err != nil {
		s.Logger.Error("preview html failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, "failed to generate newsletter preview")
		return
	}

	authRequired := s.Service.Config.SendAuthToken != ""
	defaultTo := s.Service.Config.EmailTo
	if authRequired {
		defaultTo = ""
	}

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, injectPreviewToolbar(
		entry.Rendered.HTML,
		entry.Edition,
		defaultTo,
		s.Service.Mailer.Name(),
		authRequired,
	))
}

func (s *Server) handlePreviewText(w http.ResponseWriter, r *http.Request) {
	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	refresh := parseBoolQuery(r, "refresh")

	entry, err := s.Service.FetchEdition(r.Context(), date, refresh)
	if err != nil {
		s.Logger.Error("preview text failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, "failed to generate plain-text preview")
		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)
	_, _ = io.WriteString(w, entry.Rendered.Text)
}

func (s *Server) handleNewsletterJSON(w http.ResponseWriter, r *http.Request) {
	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}
	refresh := parseBoolQuery(r, "refresh")

	entry, err := s.Service.FetchEdition(r.Context(), date, refresh)
	if err != nil {
		s.Logger.Error("newsletter json failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, "failed to generate newsletter edition")
		return
	}

	writeJSON(w, http.StatusOK, entry.Edition)
}

func (s *Server) handleSourceJSON(w http.ResponseWriter, r *http.Request) {
	date, err := s.parseDateQuery(r)
	if err != nil {
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	pillar := model.Pillar(strings.ToLower(strings.TrimSpace(r.PathValue("pillar"))))
	item, err := s.Service.FetchSource(r.Context(), pillar, date)
	if err != nil {
		if errors.Is(err, sources.ErrUnknownPillar) {
			writeJSONError(w, http.StatusNotFound, "unknown source pillar")
			return
		}
		s.Logger.Error("source fetch failed", "pillar", pillar, "error", err)
		writeJSONError(w, http.StatusBadGateway, "failed to fetch upstream source")
		return
	}

	writeJSON(w, http.StatusOK, item)
}

type sendRequest struct {
	Date    string `json:"date"`
	To      string `json:"to"`
	Refresh bool   `json:"refresh"`
}

func (s *Server) validateSendAuth(r *http.Request) bool {
	token := s.Service.Config.SendAuthToken
	if token == "" {
		return true
	}
	provided, ok := strings.CutPrefix(r.Header.Get("Authorization"), "Bearer ")
	if !ok {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(provided), []byte(token)) == 1
}

func decodeSendRequest(r *http.Request) (sendRequest, int, error) {
	if r.URL.RawQuery != "" {
		return sendRequest{}, http.StatusBadRequest, errors.New("query parameters are not supported on POST /send; send a JSON body instead")
	}

	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || !strings.EqualFold(mediaType, "application/json") {
		return sendRequest{}, http.StatusUnsupportedMediaType, errors.New("Content-Type must be application/json")
	}

	if r.Body == nil {
		return sendRequest{}, http.StatusBadRequest, errors.New("request body must be a JSON object")
	}

	dec := json.NewDecoder(io.LimitReader(r.Body, 16<<10))
	dec.DisallowUnknownFields()

	var body sendRequest
	if err := dec.Decode(&body); err != nil {
		var netErr net.Error
		if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) || (errors.As(err, &netErr) && netErr.Timeout()) {
			return sendRequest{}, http.StatusRequestTimeout, errors.New("request body read timed out")
		}
		return sendRequest{}, http.StatusBadRequest, errors.New("invalid JSON request body")
	}
	if err := dec.Decode(&struct{}{}); !errors.Is(err, io.EOF) {
		return sendRequest{}, http.StatusBadRequest, errors.New("invalid JSON request body: unexpected trailing data")
	}
	return body, http.StatusOK, nil
}

func (s *Server) handleSend(w http.ResponseWriter, r *http.Request) {
	if !s.validateSendAuth(r) {
		writeJSONError(w, http.StatusUnauthorized, "missing or invalid bearer token")
		return
	}

	body, status, err := decodeSendRequest(r)
	if err != nil {
		writeJSONError(w, status, err.Error())
		return
	}

	dateStr := strings.TrimSpace(body.Date)
	date := s.Service.Today()
	if dateStr != "" {
		parsed, err := time.Parse("2006-01-02", dateStr)
		if err != nil {
			writeJSONError(w, http.StatusBadRequest, fmt.Sprintf("invalid date %q: expected YYYY-MM-DD", dateStr))
			return
		}
		date = parsed
	}

	recipient, err := s.Service.ResolveAllowedRecipient(body.To)
	if err != nil {
		if errors.Is(err, service.ErrRecipientNotAllowed) {
			writeJSONError(w, http.StatusForbidden, err.Error())
			return
		}
		writeJSONError(w, http.StatusBadRequest, err.Error())
		return
	}

	edition, receipt, err := s.Service.SendEdition(r.Context(), date, recipient, body.Refresh)
	if err != nil {
		s.Logger.Error("send newsletter failed", "error", err)
		writeJSONError(w, http.StatusBadGateway, "failed to send newsletter edition")
		return
	}

	writeJSON(w, http.StatusOK, map[string]any{
		"status":       "sent",
		"issue_date":   edition.IssueDate,
		"issue_number": edition.IssueNumber,
		"subject":      edition.Subject,
		"generated_by": edition.GeneratedBy,
		"receipt":      receipt,
	})
}

func (s *Server) handleHealth(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, map[string]any{
		"status":          "ok",
		"title":           s.Service.Config.NewsletterTitle,
		"mailer_provider": s.Service.Mailer.Name(),
		"timezone":        s.Service.Config.Location,
	})
}

func (s *Server) parseDateQuery(r *http.Request) (time.Time, error) {
	raw := strings.TrimSpace(r.URL.Query().Get("date"))
	if raw == "" {
		return s.Service.Today(), nil
	}
	parsed, err := time.Parse("2006-01-02", raw)
	if err != nil {
		return time.Time{}, fmt.Errorf("invalid date %q: expected YYYY-MM-DD", raw)
	}
	return parsed, nil
}

func parseBoolQuery(r *http.Request, key string) bool {
	v := strings.ToLower(strings.TrimSpace(r.URL.Query().Get(key)))
	return v == "1" || v == "true" || v == "yes"
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	enc := json.NewEncoder(w)
	enc.SetIndent("", "  ")
	_ = enc.Encode(payload)
}

func writeJSONError(w http.ResponseWriter, status int, msg string) {
	writeJSON(w, status, map[string]string{
		"error": msg,
	})
}

func (s *Server) loggingMiddleware(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := time.Now()
		next.ServeHTTP(w, r)
		s.Logger.Info("http request",
			"method", r.Method,
			"path", r.URL.Path,
			"query", r.URL.RawQuery,
			"duration_ms", time.Since(start).Milliseconds(),
		)
	})
}

// injectPreviewToolbar adds a sticky browser-only preview bar at the top of GET /
// with date navigation, regenerate, and one-click "Send to my inbox".
// The actual email HTML rendered by Renderer is never modified.
func injectPreviewToolbar(doc string, ed model.Edition, defaultTo, mailerName string, authRequired bool) string {
	safeDate := html.EscapeString(ed.IssueDate)
	safeGen := html.EscapeString(ed.GeneratedBy)
	safeMailer := html.EscapeString(mailerName)
	safeTo := html.EscapeString(defaultTo)
	toPlaceholder := "you@example.com"
	authRequiredJS := "false"
	if authRequired {
		authRequiredJS = "true"
		safeTo = ""
		toPlaceholder = "Default recipient (or enter email)"
	}

	toolbar := fmt.Sprintf(`
<style>
  html { scroll-padding-top: var(--cp-bar-height, 72px); }
  @media print { #commonplace-preview-bar, .cp-skip-link { display: none !important; } }
  .cp-skip-link {
    position: absolute; left: -9999px; top: 0; z-index: 10000;
    background: #1A1918; color: #FAF8F5; padding: 8px 14px;
    font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif;
    font-size: 13px; font-weight: 600; text-decoration: none;
    border: 2px solid #FAF8F5; border-radius: 4px;
  }
  .cp-skip-link:focus {
    left: 12px; top: 10px; outline: 2px solid #B4532A; outline-offset: 2px;
  }
  #commonplace-preview-bar {
    position: sticky; top: 0; z-index: 9999;
    background: #1A1918; color: #F5F2EC;
    border-bottom: 2px solid #B4532A;
    font-family: -apple-system, BlinkMacSystemFont, 'Segoe UI', Roboto, Helvetica, Arial, sans-serif;
    font-size: 13px; padding: 10px 18px;
    display: flex; flex-wrap: wrap; align-items: center; justify-content: space-between; gap: 10px;
  }
  #commonplace-preview-bar .cp-group { display: flex; flex-wrap: wrap; align-items: center; gap: 8px; }
  #commonplace-preview-bar .cp-date-form { display: inline-flex; flex-wrap: wrap; align-items: center; gap: 6px; margin: 0; }
  #commonplace-preview-bar label { color: #F5F2EC; font-size: 12px; }
  #commonplace-preview-bar .cp-badge {
    background: #2E2B28; color: #D8CFC4; padding: 3px 8px; border-radius: 999px; font-size: 11px; letter-spacing: 0.3px;
  }
  #commonplace-preview-bar input {
    background: #2B2927; color: #FAF8F5; border: 1px solid #8A8177; border-radius: 4px;
    padding: 5px 8px; font-size: 12px; color-scheme: dark;
  }
  #commonplace-preview-bar button, #commonplace-preview-bar a.cp-btn {
    background: #2E2B28; color: #FAF8F5; border: 1px solid #8A8177; border-radius: 4px;
    padding: 6px 11px; font-size: 12px; font-weight: 600; cursor: pointer; text-decoration: none;
  }
  #commonplace-preview-bar input:focus-visible,
  #commonplace-preview-bar button:focus-visible,
  #commonplace-preview-bar a.cp-btn:focus-visible {
    outline: 2px solid #FAF8F5; outline-offset: 2px;
  }
  #commonplace-preview-bar button.cp-primary {
    background: #B4532A; border-color: #B4532A; color: #FFFFFF;
  }
  #commonplace-preview-bar button.cp-primary:hover { background: #9C4420; }
  #commonplace-preview-bar button:disabled { opacity: 0.6; cursor: wait; }
  #commonplace-preview-bar .cp-sr-only {
    position: absolute; width: 1px; height: 1px; padding: 0; margin: -1px;
    overflow: hidden; clip: rect(0, 0, 0, 0); white-space: nowrap; border: 0;
  }
  #cp-status { font-size: 12px; color: #D8CFC4; }
  #cp-error { font-size: 12px; color: #F29B9B; }
  @media (max-width: 640px) {
    html { scroll-padding-top: 0; }
    #commonplace-preview-bar { position: static; }
  }
</style>
<a class="cp-skip-link" href="#main-content">Skip to newsletter content</a>
<nav id="commonplace-preview-bar" aria-label="Preview toolbar">
  <div class="cp-group">
    <strong style="letter-spacing:0.4px;">Preview Mode</strong>
    <span class="cp-badge">%s</span>
    <span class="cp-badge">mailer: %s</span>
    <form class="cp-date-form" method="GET" action="/">
      <label for="cp-date">Issue date</label>
      <input id="cp-date" name="date" type="date" value="%s">
      <button type="submit">Load</button>
    </form>
    <a class="cp-btn" href="/?date=%s&refresh=true">Regenerate</a>
    <a class="cp-btn" href="/api/newsletter?date=%s" target="_blank" rel="noopener noreferrer">View issue JSON <span aria-hidden="true">&#8599;</span><span class="cp-sr-only"> (opens in new tab)</span></a>
  </div>
  <div class="cp-group">
    <label for="cp-to">Recipient</label>
    <input id="cp-to" type="email" autocomplete="email" value="%s" placeholder="%s" style="min-width:190px;">
    <button id="cp-send" class="cp-primary" type="button" onclick="cpSendEmail()">Send to my inbox</button>
    <span id="cp-status" role="status" aria-live="polite" aria-atomic="true"></span>
    <span id="cp-error" role="alert" aria-live="assertive" aria-atomic="true"></span>
  </div>
</nav>
<script>
const cpAuthRequired = %s;
async function cpSendEmail() {
  const btn = document.getElementById('cp-send');
  const status = document.getElementById('cp-status');
  const errEl = document.getElementById('cp-error');
  const to = document.getElementById('cp-to').value.trim();
  const date = document.getElementById('cp-date').value;
  const headers = {'Content-Type': 'application/json'};
  if (cpAuthRequired) {
    const token = window.prompt('Enter SEND_AUTH_TOKEN to send this edition:');
    if (!token || !token.trim()) {
      errEl.textContent = '';
      status.style.color = '#D8CFC4';
      status.textContent = 'Send cancelled (token required)';
      return;
    }
    headers['Authorization'] = 'Bearer ' + token.trim();
  }
  btn.disabled = true;
  btn.setAttribute('aria-busy', 'true');
  errEl.textContent = '';
  status.style.color = '#D8CFC4';
  status.textContent = 'Sending...';
  try {
    const res = await fetch('/send', {
      method: 'POST',
      headers,
      body: JSON.stringify({date, to, refresh: false})
    });
    const data = await res.json();
    if (!res.ok) throw new Error(data.error || ('HTTP ' + res.status));
    errEl.textContent = '';
    status.style.color = '#8CD19D';
    status.textContent = 'Sent via ' + (data.receipt && data.receipt.provider ? data.receipt.provider : 'mailer') + ' \u2713';
  } catch (err) {
    status.textContent = '';
    errEl.textContent = 'Error: ' + err.message;
  } finally {
    btn.disabled = false;
    btn.removeAttribute('aria-busy');
  }
}
(function() {
  const bar = document.getElementById('commonplace-preview-bar');
  if (!bar) return;
  function syncBarHeight() {
    if (window.getComputedStyle(bar).position !== 'sticky') {
      document.documentElement.style.setProperty('--cp-bar-height', '0px');
      return;
    }
    const height = Math.ceil(bar.getBoundingClientRect().height);
    document.documentElement.style.setProperty('--cp-bar-height', (height + 8) + 'px');
  }
  syncBarHeight();
  if (typeof ResizeObserver !== 'undefined') {
    new ResizeObserver(syncBarHeight).observe(bar);
  }
  window.addEventListener('resize', syncBarHeight);
})();
</script>
`, safeGen, safeMailer, safeDate, safeDate, safeDate, safeTo, toPlaceholder, authRequiredJS)

	if idx := strings.Index(doc, "<body"); idx >= 0 {
		if closeIdx := strings.Index(doc[idx:], ">"); closeIdx >= 0 {
			insertAt := idx + closeIdx + 1
			return doc[:insertAt] + toolbar + doc[insertAt:]
		}
	}
	return toolbar + doc
}
