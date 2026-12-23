package service

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ghchinoy/devfest2026/newsletter/internal/config"
	"github.com/ghchinoy/devfest2026/newsletter/internal/editorial"
	"github.com/ghchinoy/devfest2026/newsletter/internal/mailer"
	"github.com/ghchinoy/devfest2026/newsletter/internal/model"
	"github.com/ghchinoy/devfest2026/newsletter/internal/render"
	"github.com/ghchinoy/devfest2026/newsletter/internal/sources"
)

type stubSource struct {
	pillar model.Pillar
	calls  *atomic.Int32
	fn     func(ctx context.Context, date time.Time) (model.SourceItem, error)
}

func (s *stubSource) Pillar() model.Pillar { return s.pillar }

func (s *stubSource) Fetch(ctx context.Context, date time.Time) (model.SourceItem, error) {
	if s.calls != nil {
		s.calls.Add(1)
	}
	if s.fn != nil {
		return s.fn(ctx, date)
	}
	return defaultSourceItem(s.pillar, date), nil
}

func defaultSourceItem(pillar model.Pillar, date time.Time) model.SourceItem {
	return model.SourceItem{
		Pillar:      pillar,
		PillarLabel: string(pillar),
		SourceName:  "Test Source",
		Date:        date.Format("2006-01-02"),
		Title:       "Item for " + string(pillar),
		Summary:     "Summary for " + string(pillar),
		SourceURL:   "https://example.com/" + string(pillar),
	}
}

type stubWriter struct {
	calls *atomic.Int32
	fn    func(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error)
}

func (w *stubWriter) Compose(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
	n := int32(1)
	if w.calls != nil {
		n = w.calls.Add(1)
	}
	if w.fn != nil {
		return w.fn(ctx, date, items)
	}
	return defaultEdition(date, items, fmt.Sprintf("Edition #%d for %s", n, date.Format("2006-01-02"))), nil
}

func defaultEdition(date time.Time, items []model.SourceItem, subject string) model.Edition {
	sections := make([]model.Section, 0, len(items))
	for _, it := range items {
		sections = append(sections, model.Section{
			Pillar:            it.Pillar,
			Eyebrow:           string(it.Pillar),
			Headline:          it.Title,
			BodyParagraphs:    []string{it.Summary},
			Takeaway:          "Takeaway",
			GoDeeperLabel:     "Read more",
			GoDeeperURL:       it.SourceURL,
			SourceAttribution: it.SourceName,
			Raw:               it,
		})
	}
	return model.Edition{
		Title:         "The Daily Commonplace",
		Tagline:       "Test tagline",
		IssueDate:     date.Format("2006-01-02"),
		FormattedDate: date.Format("January 2, 2006"),
		IssueNumber:   1,
		ReadTimeMin:   3,
		Subject:       subject,
		PreviewText:   "Preview",
		OpeningTitle:  "Opening",
		OpeningNote:   []string{"Welcome."},
		Sections:      sections,
		ClosingNote:   "Goodbye.",
		GeneratedBy:   "test-writer",
		GeneratedAt:   time.Now().UTC(),
	}
}

type recordingMailer struct {
	calls []mailer.Message
}

func (m *recordingMailer) Name() string { return "recording" }
func (m *recordingMailer) Send(_ context.Context, msg mailer.Message) (mailer.Receipt, error) {
	m.calls = append(m.calls, msg)
	return mailer.Receipt{Provider: "recording", To: msg.To}, nil
}

func newTestService(t *testing.T, reg *sources.Registry, writer *stubWriter) *NewsletterService {
	t.Helper()
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	cfg := config.Config{
		NewsletterTitle: "The Daily Commonplace",
		Location:        "UTC",
		DryRunDir:       t.TempDir(),
	}
	return New(cfg, reg, writer, renderer, mailer.NewDryRunMailer(cfg.DryRunDir), logger)
}

func newSendTestService(t *testing.T, emailTo string, allowlist []string) (*NewsletterService, *recordingMailer) {
	t.Helper()
	cfg := config.Config{
		NewsletterTitle:       "Test Newsletter",
		NewsletterTagline:     "Tagline",
		Location:              "UTC",
		EmailFrom:             "sender@example.com",
		EmailTo:               emailTo,
		AllowedSendRecipients: allowlist,
	}
	reg := sources.NewRegistryFromSources(
		&stubSource{pillar: model.PillarArt},
		&stubSource{pillar: model.PillarSpace},
		&stubSource{pillar: model.PillarHistory},
	)
	writer := editorial.NewWriter(cfg, nil, nil)
	renderer, err := render.New()
	if err != nil {
		t.Fatalf("render.New() error = %v", err)
	}
	ml := &recordingMailer{}
	return New(cfg, reg, writer, renderer, ml, nil), ml
}

func TestFetchEdition_CoalescesConcurrentColdMisses(t *testing.T) {
	var sourceCalls atomic.Int32
	var composeCalls atomic.Int32

	release := make(chan struct{})
	var artStarted atomic.Bool
	startedCh := make(chan struct{}, 1)

	makeSrc := func(p model.Pillar) sources.Source {
		return &stubSource{
			pillar: p,
			calls:  &sourceCalls,
			fn: func(ctx context.Context, date time.Time) (model.SourceItem, error) {
				if p == model.PillarArt && artStarted.CompareAndSwap(false, true) {
					startedCh <- struct{}{}
				}
				select {
				case <-release:
					return defaultSourceItem(p, date), nil
				case <-ctx.Done():
					return model.SourceItem{}, ctx.Err()
				}
			},
		}
	}

	reg := sources.NewRegistryFromSources(
		makeSrc(model.PillarArt),
		makeSrc(model.PillarSpace),
		makeSrc(model.PillarHistory),
	)
	writer := &stubWriter{calls: &composeCalls}
	svc := newTestService(t, reg, writer)

	date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	const concurrency = 10

	type result struct {
		entry CachedEdition
		err   error
	}
	results := make([]result, concurrency)

	var wg sync.WaitGroup
	wg.Add(concurrency)
	for i := range concurrency {
		go func(idx int) {
			defer wg.Done()
			entry, err := svc.FetchEdition(context.Background(), date, false)
			results[idx] = result{entry: entry, err: err}
		}(i)
	}

	// Wait until the single leader build has started fetching, then allow sibling
	// goroutines to queue on the in-flight entry before releasing.
	<-startedCh
	deadline := time.Now().Add(2 * time.Second)
	for time.Now().Before(deadline) {
		svc.mu.RLock()
		_, active := svc.inFlight["2026-12-23"]
		svc.mu.RUnlock()
		if active {
			break
		}
		time.Sleep(5 * time.Millisecond)
	}
	time.Sleep(25 * time.Millisecond)
	close(release)
	wg.Wait()

	for i, res := range results {
		if res.err != nil {
			t.Fatalf("caller %d FetchEdition() error = %v", i, res.err)
		}
		if res.entry.Edition.Subject != results[0].entry.Edition.Subject {
			t.Errorf("caller %d subject = %q, want %q", i, res.entry.Edition.Subject, results[0].entry.Edition.Subject)
		}
	}

	if got := sourceCalls.Load(); got != 3 {
		t.Errorf("source fetch calls = %d, want 3 (one FetchAll across 3 pillars)", got)
	}
	if got := composeCalls.Load(); got != 1 {
		t.Errorf("writer compose calls = %d, want 1", got)
	}

	// Subsequent call must hit the warm cache with zero additional fetches or composes.
	cached, err := svc.FetchEdition(context.Background(), date, false)
	if err != nil {
		t.Fatalf("warm cache FetchEdition() error = %v", err)
	}
	if cached.Edition.Subject != results[0].entry.Edition.Subject {
		t.Errorf("warm cache subject = %q, want %q", cached.Edition.Subject, results[0].entry.Edition.Subject)
	}
	if got := sourceCalls.Load(); got != 3 {
		t.Errorf("source fetch calls after warm hit = %d, want 3", got)
	}
	if got := composeCalls.Load(); got != 1 {
		t.Errorf("writer compose calls after warm hit = %d, want 1", got)
	}
}

func TestFetchEdition_CallerCancellationDoesNotAbortSiblings(t *testing.T) {
	var sourceCalls atomic.Int32
	var composeCalls atomic.Int32

	buildStarted := make(chan struct{})
	releaseBuild := make(chan struct{})

	reg := sources.NewRegistryFromSources(
		&stubSource{
			pillar: model.PillarArt,
			calls:  &sourceCalls,
			fn: func(ctx context.Context, date time.Time) (model.SourceItem, error) {
				close(buildStarted)
				select {
				case <-releaseBuild:
					return defaultSourceItem(model.PillarArt, date), nil
				case <-ctx.Done():
					return model.SourceItem{}, ctx.Err()
				}
			},
		},
		&stubSource{pillar: model.PillarSpace, calls: &sourceCalls},
		&stubSource{pillar: model.PillarHistory, calls: &sourceCalls},
	)
	writer := &stubWriter{calls: &composeCalls}
	svc := newTestService(t, reg, writer)

	date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

	ctx1, cancel1 := context.WithCancel(context.Background())
	err1Ch := make(chan error, 1)
	go func() {
		_, err := svc.FetchEdition(ctx1, date, false)
		err1Ch <- err
	}()

	// Wait until the first caller has started the in-flight build.
	<-buildStarted

	// Launch second caller joining the same in-flight build.
	type res2 struct {
		entry CachedEdition
		err   error
	}
	res2Ch := make(chan res2, 1)
	go func() {
		entry, err := svc.FetchEdition(context.Background(), date, false)
		res2Ch <- res2{entry: entry, err: err}
	}()

	// Give caller 2 a brief moment to attach to the in-flight entry, then cancel caller 1.
	time.Sleep(20 * time.Millisecond)
	cancel1()

	// Caller 1 must return context.Canceled immediately without waiting for releaseBuild.
	select {
	case err := <-err1Ch:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("caller 1 error = %v, want context.Canceled", err)
		}
	case <-time.After(time.Second):
		t.Fatal("caller 1 did not return immediately after context cancellation")
	}

	// Release the shared build; caller 2 must succeed and cache must be populated.
	close(releaseBuild)

	select {
	case r := <-res2Ch:
		if r.err != nil {
			t.Fatalf("caller 2 FetchEdition() error = %v", r.err)
		}
		if r.entry.Edition.IssueDate != "2026-12-23" {
			t.Errorf("caller 2 IssueDate = %q, want %q", r.entry.Edition.IssueDate, "2026-12-23")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("caller 2 timed out waiting for shared edition build")
	}

	svc.mu.RLock()
	cached, ok := svc.cache["2026-12-23"]
	_, stillInFlight := svc.inFlight["2026-12-23"]
	svc.mu.RUnlock()

	if !ok {
		t.Fatal("expected s.cache[2026-12-23] to be populated after shared build completed")
	}
	if cached.Edition.IssueDate != "2026-12-23" {
		t.Errorf("cached IssueDate = %q, want %q", cached.Edition.IssueDate, "2026-12-23")
	}
	if stillInFlight {
		t.Error("expected s.inFlight[2026-12-23] to be cleaned up")
	}
	if got := composeCalls.Load(); got != 1 {
		t.Errorf("compose calls = %d, want 1", got)
	}
}

func TestFetchEdition_RefreshBypassesWarmCache(t *testing.T) {
	var sourceCalls atomic.Int32
	var composeCalls atomic.Int32

	reg := sources.NewRegistryFromSources(
		&stubSource{pillar: model.PillarArt, calls: &sourceCalls},
		&stubSource{pillar: model.PillarSpace, calls: &sourceCalls},
		&stubSource{pillar: model.PillarHistory, calls: &sourceCalls},
	)
	writer := &stubWriter{calls: &composeCalls}
	svc := newTestService(t, reg, writer)

	date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

	first, err := svc.FetchEdition(context.Background(), date, false)
	if err != nil {
		t.Fatalf("initial FetchEdition() error = %v", err)
	}
	if first.Edition.Subject != "Edition #1 for 2026-12-23" {
		t.Fatalf("initial subject = %q, want %q", first.Edition.Subject, "Edition #1 for 2026-12-23")
	}

	refreshed, err := svc.FetchEdition(context.Background(), date, true)
	if err != nil {
		t.Fatalf("refresh FetchEdition() error = %v", err)
	}
	if refreshed.Edition.Subject != "Edition #2 for 2026-12-23" {
		t.Errorf("refreshed subject = %q, want %q", refreshed.Edition.Subject, "Edition #2 for 2026-12-23")
	}

	// Cache should now serve the refreshed edition without re-running sources/writer.
	afterRefresh, err := svc.FetchEdition(context.Background(), date, false)
	if err != nil {
		t.Fatalf("post-refresh FetchEdition() error = %v", err)
	}
	if afterRefresh.Edition.Subject != refreshed.Edition.Subject {
		t.Errorf("cached subject after refresh = %q, want %q", afterRefresh.Edition.Subject, refreshed.Edition.Subject)
	}
	if got := sourceCalls.Load(); got != 6 {
		t.Errorf("source calls = %d, want 6", got)
	}
	if got := composeCalls.Load(); got != 2 {
		t.Errorf("compose calls = %d, want 2", got)
	}
}

func TestFetchEdition_DistinctDatesRunInParallel(t *testing.T) {
	// Barrier requires both dates to be inside Fetch simultaneously.
	// If builds were serialized, this would deadlock until the context times out.
	var arrived atomic.Int32
	bothArrived := make(chan struct{})

	reg := sources.NewRegistryFromSources(
		&stubSource{
			pillar: model.PillarArt,
			fn: func(ctx context.Context, date time.Time) (model.SourceItem, error) {
				if arrived.Add(1) == 2 {
					close(bothArrived)
				}
				select {
				case <-bothArrived:
					return defaultSourceItem(model.PillarArt, date), nil
				case <-ctx.Done():
					return model.SourceItem{}, ctx.Err()
				}
			},
		},
		&stubSource{pillar: model.PillarSpace},
		&stubSource{pillar: model.PillarHistory},
	)
	svc := newTestService(t, reg, &stubWriter{})

	dateA := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)
	dateB := time.Date(2026, 12, 24, 0, 0, 0, 0, time.UTC)

	ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
	defer cancel()

	var wg sync.WaitGroup
	wg.Add(2)
	errs := make([]error, 2)
	entries := make([]CachedEdition, 2)

	go func() {
		defer wg.Done()
		entries[0], errs[0] = svc.FetchEdition(ctx, dateA, false)
	}()
	go func() {
		defer wg.Done()
		entries[1], errs[1] = svc.FetchEdition(ctx, dateB, false)
	}()

	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Fatalf("date %d FetchEdition() error = %v", i, err)
		}
	}
	if entries[0].Edition.IssueDate != "2026-12-23" || entries[1].Edition.IssueDate != "2026-12-24" {
		t.Errorf("got dates (%q, %q), want (2026-12-23, 2026-12-24)",
			entries[0].Edition.IssueDate, entries[1].Edition.IssueDate)
	}
}

func TestFetchEdition_ErrorAndPanicCleanup(t *testing.T) {
	t.Run("error unblocks waiters and allows retry", func(t *testing.T) {
		var composeCalls atomic.Int32
		started := make(chan struct{}, 1)
		release := make(chan struct{})

		reg := sources.NewRegistryFromSources(
			&stubSource{pillar: model.PillarArt},
			&stubSource{pillar: model.PillarSpace},
			&stubSource{pillar: model.PillarHistory},
		)
		writer := &stubWriter{
			calls: &composeCalls,
			fn: func(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
				if composeCalls.Load() == 1 {
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					return model.Edition{}, errors.New("synthetic compose failure")
				}
				return defaultEdition(date, items, "Recovered Edition"), nil
			},
		}
		svc := newTestService(t, reg, writer)
		date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

		errs := make([]error, 3)
		var wg sync.WaitGroup
		wg.Add(3)
		for i := range 3 {
			go func(idx int) {
				defer wg.Done()
				_, errs[idx] = svc.FetchEdition(context.Background(), date, false)
			}(i)
		}

		<-started
		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()

		for i, err := range errs {
			if err == nil || !strings.Contains(err.Error(), "compose edition") {
				t.Errorf("caller %d error = %v, want wrapped compose edition error", i, err)
			}
		}

		// Subsequent retry must succeed (inFlight cleaned up and cache not poisoned).
		entry, err := svc.FetchEdition(context.Background(), date, false)
		if err != nil {
			t.Fatalf("retry FetchEdition() error = %v", err)
		}
		if entry.Edition.Subject != "Recovered Edition" {
			t.Errorf("retry subject = %q, want %q", entry.Edition.Subject, "Recovered Edition")
		}
	})

	t.Run("panic unblocks waiters and cleans up in-flight map", func(t *testing.T) {
		var composeCalls atomic.Int32
		started := make(chan struct{}, 1)
		release := make(chan struct{})

		reg := sources.NewRegistryFromSources(
			&stubSource{pillar: model.PillarArt},
			&stubSource{pillar: model.PillarSpace},
			&stubSource{pillar: model.PillarHistory},
		)
		writer := &stubWriter{
			calls: &composeCalls,
			fn: func(ctx context.Context, date time.Time, items []model.SourceItem) (model.Edition, error) {
				if composeCalls.Load() == 1 {
					select {
					case started <- struct{}{}:
					default:
					}
					<-release
					panic("boom")
				}
				return defaultEdition(date, items, "Post-Panic Edition"), nil
			},
		}
		svc := newTestService(t, reg, writer)
		date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

		errs := make([]error, 2)
		var wg sync.WaitGroup
		wg.Add(2)
		for i := range 2 {
			go func(idx int) {
				defer wg.Done()
				_, errs[idx] = svc.FetchEdition(context.Background(), date, false)
			}(i)
		}

		<-started
		time.Sleep(20 * time.Millisecond)
		close(release)
		wg.Wait()

		for i, err := range errs {
			if err == nil || !strings.Contains(err.Error(), "boom") {
				t.Errorf("caller %d error = %v, want panic error containing boom", i, err)
			}
		}

		svc.mu.RLock()
		_, stillInFlight := svc.inFlight["2026-12-23"]
		_, cached := svc.cache["2026-12-23"]
		svc.mu.RUnlock()
		if stillInFlight {
			t.Error("expected inFlight entry to be removed after panic")
		}
		if cached {
			t.Error("expected cache entry not to be populated after panic")
		}

		entry, err := svc.FetchEdition(context.Background(), date, false)
		if err != nil {
			t.Fatalf("post-panic retry FetchEdition() error = %v", err)
		}
		if entry.Edition.Subject != "Post-Panic Edition" {
			t.Errorf("post-panic subject = %q, want %q", entry.Edition.Subject, "Post-Panic Edition")
		}
	})
}

func TestFetchEdition_PartialSourceFallbackAndAllFailWrapping(t *testing.T) {
	date := time.Date(2026, 12, 23, 0, 0, 0, 0, time.UTC)

	t.Run("partial source failure continues with available pillars", func(t *testing.T) {
		reg := sources.NewRegistryFromSources(
			&stubSource{
				pillar: model.PillarArt,
				fn: func(context.Context, time.Time) (model.SourceItem, error) {
					return model.SourceItem{}, errors.New("artic 403")
				},
			},
			&stubSource{pillar: model.PillarSpace},
			&stubSource{pillar: model.PillarHistory},
		)
		svc := newTestService(t, reg, &stubWriter{})

		entry, err := svc.FetchEdition(context.Background(), date, false)
		if err != nil {
			t.Fatalf("FetchEdition() error = %v, want nil on partial source success", err)
		}
		if len(entry.Edition.Sections) != 2 {
			t.Errorf("len(Sections) = %d, want 2", len(entry.Edition.Sections))
		}
	})

	t.Run("all sources failing wraps fetch sources error", func(t *testing.T) {
		failFn := func(context.Context, time.Time) (model.SourceItem, error) {
			return model.SourceItem{}, errors.New("upstream down")
		}
		reg := sources.NewRegistryFromSources(
			&stubSource{pillar: model.PillarArt, fn: failFn},
			&stubSource{pillar: model.PillarSpace, fn: failFn},
			&stubSource{pillar: model.PillarHistory, fn: failFn},
		)
		svc := newTestService(t, reg, &stubWriter{})

		_, err := svc.FetchEdition(context.Background(), date, false)
		if err == nil || !strings.Contains(err.Error(), "fetch sources") {
			t.Fatalf("FetchEdition() error = %v, want wrapped fetch sources error", err)
		}
	})
}

func TestResolveAllowedRecipient(t *testing.T) {
	t.Run("defaults to EMAIL_TO when override is empty", func(t *testing.T) {
		svc, _ := newSendTestService(t, "owner@example.com", nil)
		got, err := svc.ResolveAllowedRecipient("")
		if err != nil {
			t.Fatalf("ResolveAllowedRecipient() error = %v", err)
		}
		if got != "owner@example.com" {
			t.Fatalf("ResolveAllowedRecipient() = %q, want %q", got, "owner@example.com")
		}
	})

	t.Run("allows override matching EMAIL_TO case-insensitively", func(t *testing.T) {
		svc, _ := newSendTestService(t, "owner@example.com", nil)
		got, err := svc.ResolveAllowedRecipient("OWNER@example.com")
		if err != nil {
			t.Fatalf("ResolveAllowedRecipient() error = %v", err)
		}
		if got != "OWNER@example.com" {
			t.Fatalf("ResolveAllowedRecipient() = %q, want %q", got, "OWNER@example.com")
		}
	})

	t.Run("allows override in ALLOWED_SEND_RECIPIENTS", func(t *testing.T) {
		svc, _ := newSendTestService(t, "owner@example.com", []string{"partner@example.com"})
		got, err := svc.ResolveAllowedRecipient("partner@example.com")
		if err != nil {
			t.Fatalf("ResolveAllowedRecipient() error = %v", err)
		}
		if got != "partner@example.com" {
			t.Fatalf("ResolveAllowedRecipient() = %q, want %q", got, "partner@example.com")
		}
	})

	t.Run("rejects unauthorized override", func(t *testing.T) {
		svc, _ := newSendTestService(t, "owner@example.com", []string{"partner@example.com"})
		_, err := svc.ResolveAllowedRecipient("attacker@example.invalid")
		if !errors.Is(err, ErrRecipientNotAllowed) {
			t.Fatalf("ResolveAllowedRecipient() error = %v, want ErrRecipientNotAllowed", err)
		}
	})
}

func TestSendEdition_DirectCLIOverridePreserved(t *testing.T) {
	date := time.Date(2026, 11, 20, 0, 0, 0, 0, time.UTC)
	svc, ml := newSendTestService(t, "owner@example.com", nil)
	_, receipt, err := svc.SendEdition(context.Background(), date, "adhoc-cli@example.com", false)
	if err != nil {
		t.Fatalf("SendEdition() error = %v", err)
	}
	if receipt.To != "adhoc-cli@example.com" || len(ml.calls) != 1 {
		t.Fatalf("got receipt.To=%q calls=%d, want adhoc-cli@example.com and 1 call", receipt.To, len(ml.calls))
	}
}
