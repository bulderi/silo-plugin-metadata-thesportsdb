package provider

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"golang.org/x/time/rate"
)

func TestAPIClientRateLimitPauseAndRecovery(t *testing.T) {
	t.Parallel()

	var mu sync.Mutex
	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	clock := func() time.Time {
		mu.Lock()
		defer mu.Unlock()
		return now
	}
	advance := func(d time.Duration) {
		mu.Lock()
		now = now.Add(d)
		mu.Unlock()
	}

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		if n == 1 {
			w.Header().Set("Retry-After", "30")
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"100300","strEvent":"UFC 300 Alpha vs Beta","dateEvent":"2024-04-13"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 1),
		WithClock(clock),
		WithMaxInlineWait(0),
	)

	// First call hits HTTP 429 and sets a 30s pause.
	_, err := api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("first LookupEvent() err = %v, want ErrRateLimited", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}

	// Second call while paused fails fast with zero outbound traffic.
	advance(10 * time.Second)
	_, err = api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("paused LookupEvent() err = %v, want ErrRateLimited", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("paused call should not hit server: hits = %d", hits.Load())
	}

	// After pause expires, lookup succeeds and caches the event.
	advance(25 * time.Second)
	ev, err := api.LookupEvent(context.Background(), "100300")
	if err != nil {
		t.Fatalf("recovered LookupEvent() err = %v", err)
	}
	if ev == nil || ev.StrEvent != "UFC 300 Alpha vs Beta" {
		t.Fatalf("recovered event = %+v", ev)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
}

func TestAPIClientSecretRedactionOnNetworkAndAuthErrors(t *testing.T) {
	t.Parallel()

	const secretKey = "patreon-secret-token-987654"

	// Closed server produces a *url.Error containing the full request URL.
	closedSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {}))
	closedURL := closedSrv.URL
	closedSrv.Close()

	api := NewAPIClient(
		WithBaseURL(closedURL),
		WithRateLimit(rate.Inf, 1),
	)
	api.SetAPIKey(secretKey)

	_, err := api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("closed server err = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("error leaked secret API key: %q", err.Error())
	}

	// 401/403 maps to ErrKeyRejected without leaking the key.
	authSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.WriteHeader(http.StatusUnauthorized)
	}))
	t.Cleanup(authSrv.Close)

	api2 := NewAPIClient(
		WithBaseURL(authSrv.URL),
		WithHTTPClient(authSrv.Client()),
		WithRateLimit(rate.Inf, 1),
	)
	api2.SetAPIKey(secretKey)

	_, err = api2.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrKeyRejected) {
		t.Fatalf("401 err = %v, want ErrKeyRejected", err)
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("401 error leaked secret API key: %q", err.Error())
	}
}

func TestAPIClientErrorMappingAndStringEmptyPayloads(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		status  int
		body    string
		apiKey  string
		wantErr error
	}{
		{
			name:    "503 unavailable",
			status:  http.StatusServiceUnavailable,
			body:    "maintenance",
			wantErr: ErrUnavailable,
		},
		{
			name:    "garbled json -> unusable",
			status:  http.StatusOK,
			body:    "<html>bad gateway</html>",
			wantErr: ErrUnusableAnswer,
		},
		{
			name:    "invalid key json message -> rejected",
			status:  http.StatusOK,
			body:    `{"message":"Invalid API key"}`,
			apiKey:  "badkey",
			wantErr: ErrKeyRejected,
		},
		{
			name:    "404 non-json with custom key -> rejected",
			status:  http.StatusNotFound,
			body:    `<html>Not Found</html>`,
			apiKey:  "badkey",
			wantErr: ErrKeyRejected,
		},
		{
			name:    "string no data found -> empty ok",
			status:  http.StatusOK,
			body:    `{"event":"no data found"}`,
			wantErr: nil,
		},
		{
			name:    "null event list -> empty ok",
			status:  http.StatusOK,
			body:    `{"event":null}`,
			wantErr: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				w.WriteHeader(tt.status)
				_, _ = w.Write([]byte(tt.body))
			}))
			t.Cleanup(srv.Close)

			api := NewAPIClient(
				WithBaseURL(srv.URL),
				WithHTTPClient(srv.Client()),
				WithRateLimit(rate.Inf, 1),
			)
			if tt.apiKey != "" {
				api.SetAPIKey(tt.apiKey)
			}

			events, err := api.SearchEvents(context.Background(), "UFC 300", "2024")
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("SearchEvents() err = %v, want %v", err, tt.wantErr)
				}
				return
			}
			if err != nil {
				t.Fatalf("SearchEvents() unexpected err = %v", err)
			}
			if len(events) != 0 {
				t.Fatalf("SearchEvents() = %+v, want empty", events)
			}
		})
	}
}

func TestAPIClientSingleFlightCoalescesConcurrentSeasonRequests(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	gate := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"200101","strEvent":"UFC 310 Alpha vs Beta","dateEvent":"2025-02-08"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)

	const workers = 8
	var wg sync.WaitGroup
	errs := make(chan error, workers)
	for range workers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			evs, err := api.EventsSeason(context.Background(), "4443", "2025")
			if err != nil {
				errs <- err
				return
			}
			if len(evs) != 1 || evs[0].IDEvent != "200101" {
				errs <- errors.New("unexpected events payload")
			}
		}()
	}

	// Let all goroutines queue on the singleFlight call before releasing.
	time.Sleep(25 * time.Millisecond)
	close(gate)
	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("concurrent EventsSeason() failed: %v", err)
	}
	if got := hits.Load(); got != 1 {
		t.Fatalf("upstream hits = %d, want 1", got)
	}
	// Season rows are incomplete and must not be served as full events.
	if ev, ok := api.eventsByID.Get("200101"); ok {
		t.Fatalf("eventsByID.Get(200101) = %+v, want no entry", ev)
	}
}

func TestAPIClientSetAPIKeyClearsSeasonCache(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		n := hits.Add(1)
		w.Header().Set("Content-Type", "application/json")
		if strings.Contains(r.URL.Path, "/123/") {
			_, _ = w.Write([]byte(`{"events":[{"idEvent":"1","strEvent":"Event 1"}]}`))
		} else {
			_, _ = w.Write([]byte(`{"events":[{"idEvent":"1","strEvent":"Event 1"},{"idEvent":"2","strEvent":"Event 2"}]}`))
		}
		_ = n
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)

	evs1, err := api.EventsSeason(context.Background(), "4443", "2025")
	if err != nil || len(evs1) != 1 {
		t.Fatalf("free key EventsSeason() = (%d, %v), want 1", len(evs1), err)
	}

	// Switching to a custom key must clear the truncated free-key season cache.
	api.SetAPIKey("custom-patreon-key")
	evs2, err := api.EventsSeason(context.Background(), "4443", "2025")
	if err != nil || len(evs2) != 2 {
		t.Fatalf("custom key EventsSeason() = (%d, %v), want 2", len(evs2), err)
	}
	if hits.Load() != 2 {
		t.Fatalf("hits = %d, want 2", hits.Load())
	}
}

func TestAPIClientRejectsNonDigitIDsWithoutNetwork(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRateLimit(rate.Inf, 10))
	ctx := context.Background()

	if ev, err := api.LookupEvent(ctx, "../etc/passwd"); err != nil || ev != nil {
		t.Fatalf("LookupEvent(traversal) = (%+v, %v), want (nil, nil)", ev, err)
	}
	if l, err := api.LookupLeague(ctx, "4443&extra=1"); err != nil || l != nil {
		t.Fatalf("LookupLeague(injection) = (%+v, %v), want (nil, nil)", l, err)
	}
	if hits.Load() != 0 {
		t.Fatalf("invalid IDs made %d network requests", hits.Load())
	}
}

func TestAPIClientInlineWaitRespectsRequestDeadline(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		hits.Add(1)
		w.Header().Set("Retry-After", "30")
		w.WriteHeader(http.StatusTooManyRequests)
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
		WithMaxInlineWait(60*time.Second),
	)

	// Short deadline must fail fast with ErrRateLimited instead of blocking 30s.
	ctx, cancel := context.WithTimeout(context.Background(), 200*time.Millisecond)
	defer cancel()
	_, err := api.LookupEvent(ctx, "100300")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("LookupEvent() err = %v, want ErrRateLimited", err)
	}
	if hits.Load() != 1 {
		t.Fatalf("hits = %d, want 1", hits.Load())
	}
}

func TestAPIClientHTTPTimeoutMapsToUnavailable(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-block:
		case <-r.Context().Done():
		}
	}))
	t.Cleanup(func() {
		close(block)
		srv.Close()
	})

	hc := srv.Client()
	hc.Timeout = 50 * time.Millisecond
	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(hc),
		WithRateLimit(rate.Inf, 10),
	)

	_, err := api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("httpClient timeout err = %v, want ErrUnavailable", err)
	}
}

func TestAPIClientLimiterDeadlineMapsToRateLimited(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"100300","strEvent":"UFC 300 Alpha vs Beta"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Every(10*time.Second), 1),
	)

	// Consume the single burst token.
	if _, err := api.LookupEvent(context.Background(), "100300"); err != nil {
		t.Fatalf("first LookupEvent() err = %v", err)
	}

	// Second request with a deadline shorter than the 10s limiter reservation
	// must map to ErrRateLimited rather than an unknown error.
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := api.LookupEvent(ctx, "100301")
	if !errors.Is(err, ErrRateLimited) {
		t.Fatalf("limiter deadline err = %v, want ErrRateLimited", err)
	}
}

func TestAPIClientSingleFlightWaiterRespectsContextCancel(t *testing.T) {
	t.Parallel()

	gate := make(chan struct{})
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		close(started)
		<-gate
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"200101","strEvent":"UFC 310 Alpha vs Beta"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)

	leaderDone := make(chan error, 1)
	go func() {
		_, err := api.EventsSeason(context.Background(), "4443", "2025")
		leaderDone <- err
	}()
	<-started

	waiterCtx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	_, err := api.EventsSeason(waiterCtx, "4443", "2025")
	if !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("waiter err = %v, want context.DeadlineExceeded", err)
	}

	close(gate)
	if leaderErr := <-leaderDone; leaderErr != nil {
		t.Fatalf("leader failed after waiter canceled: %v", leaderErr)
	}
}

// A caller that joined another caller's lookup must not inherit that caller's
// cancellation.
func TestAPIClientSingleFlightWaiterSurvivesLeaderCancel(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	started := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			close(started)
			<-r.Context().Done()
			return
		}
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"200101","strEvent":"UFC 310 Alpha vs Beta"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRateLimit(rate.Inf, 10))

	leaderCtx, cancelLeader := context.WithCancel(t.Context())
	defer cancelLeader()
	leaderDone := make(chan error, 1)
	go func() {
		_, err := api.EventsSeason(leaderCtx, "4443", "2025")
		leaderDone <- err
	}()
	<-started

	waiterDone := make(chan error, 1)
	go func() {
		events, err := api.EventsSeason(t.Context(), "4443", "2025")
		if err == nil && len(events) != 1 {
			err = errors.New("unexpected events payload")
		}
		waiterDone <- err
	}()
	time.Sleep(25 * time.Millisecond) // Let the waiter join the leader's lookup.
	cancelLeader()

	if err := <-leaderDone; !errors.Is(err, context.Canceled) {
		t.Errorf("leader err = %v, want context.Canceled", err)
	}
	if err := <-waiterDone; err != nil {
		t.Errorf("waiter err = %v, want its own successful lookup", err)
	}
	if got := hits.Load(); got != 2 {
		t.Errorf("upstream hits = %d, want 2", got)
	}
}

func TestAPIClientRefusesCrossHostRedirect(t *testing.T) {
	t.Parallel()

	const secretKey = "redirect-secret-key-42"
	var targetHits atomic.Int32
	targetSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		targetHits.Add(1)
		w.WriteHeader(http.StatusOK)
	}))
	t.Cleanup(targetSrv.Close)

	srcSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, targetSrv.URL+r.URL.Path, http.StatusFound)
	}))
	t.Cleanup(srcSrv.Close)

	api := NewAPIClient(
		WithBaseURL(srcSrv.URL),
		WithHTTPClient(srcSrv.Client()),
		WithRateLimit(rate.Inf, 10),
	)
	api.SetAPIKey(secretKey)

	_, err := api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrUnavailable) {
		t.Fatalf("cross-host redirect err = %v, want ErrUnavailable", err)
	}
	if strings.Contains(err.Error(), secretKey) {
		t.Fatalf("cross-host redirect error leaked API key: %q", err.Error())
	}
	if targetHits.Load() != 0 {
		t.Fatalf("cross-host redirect target received %d requests, want 0", targetHits.Load())
	}
}

func TestAPIClientDescriptionWithInvalidKeyPhraseSucceeds(t *testing.T) {
	t.Parallel()

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"100300","strEvent":"UFC 300 Alpha vs Beta","strDescriptionEN":"Commentary mentioning invalid key and invalid api key phrases."}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)

	ev, err := api.LookupEvent(context.Background(), "100300")
	if err != nil {
		t.Fatalf("LookupEvent() unexpected err = %v", err)
	}
	if ev == nil || !strings.Contains(ev.StrDescriptionEN, "invalid api key") {
		t.Fatalf("LookupEvent() = %+v, want decoded event", ev)
	}
}

func TestAPIClientInlineWaitRetriesAndSucceeds(t *testing.T) {
	t.Parallel()

	var hits atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if hits.Add(1) == 1 {
			w.WriteHeader(http.StatusTooManyRequests)
			return
		}
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"events":[{"idEvent":"100300","strEvent":"UFC 300 Alpha vs Beta"}]}`))
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
		withRetryTiming(10*time.Millisecond, 10*time.Millisecond, 0),
		WithMaxInlineWait(time.Second),
	)

	ev, err := api.LookupEvent(context.Background(), "100300")
	if err != nil {
		t.Fatalf("LookupEvent() err = %v, want inline retry success", err)
	}
	if ev == nil || ev.IDEvent != "100300" {
		t.Fatalf("LookupEvent() = %+v, want event 100300", ev)
	}
	if got := hits.Load(); got != 2 {
		t.Fatalf("hits = %d, want 2", got)
	}
}

func TestAPIClientKeyPacing(t *testing.T) {
	t.Parallel()

	api := NewAPIClient()
	if got := api.limiter.Limit(); got != rate.Every(freeKeyInterval) || api.limiter.Burst() != freeKeyBurst {
		t.Fatalf("default limiter = (%v, %d), want (%v, %d)", got, api.limiter.Burst(), rate.Every(freeKeyInterval), freeKeyBurst)
	}

	api.SetAPIKey("custom-patreon-key")
	if got := api.limiter.Limit(); got != rate.Every(customKeyInterval) || api.limiter.Burst() != customKeyBurst {
		t.Fatalf("custom key limiter = (%v, %d), want (%v, %d)", got, api.limiter.Burst(), rate.Every(customKeyInterval), customKeyBurst)
	}

	api.SetAPIKey("")
	if got := api.limiter.Limit(); got != rate.Every(freeKeyInterval) || api.limiter.Burst() != freeKeyBurst {
		t.Fatalf("restored free key limiter = (%v, %d), want (%v, %d)", got, api.limiter.Burst(), rate.Every(freeKeyInterval), freeKeyBurst)
	}
}

func TestAPIClientRejectsOversizedResponseBody(t *testing.T) {
	t.Parallel()

	const customKey = "custom-oversize-key"
	chunk := bytes.Repeat([]byte("a"), 64*1024)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		// Stream slightly more than maxResponseBytes.
		for written := 0; written <= maxResponseBytes; written += len(chunk) {
			if _, err := w.Write(chunk); err != nil {
				return
			}
		}
	}))
	t.Cleanup(srv.Close)

	api := NewAPIClient(
		WithBaseURL(srv.URL),
		WithHTTPClient(srv.Client()),
		WithRateLimit(rate.Inf, 10),
	)
	api.SetAPIKey(customKey)

	_, err := api.LookupEvent(context.Background(), "100300")
	if !errors.Is(err, ErrUnusableAnswer) {
		t.Fatalf("oversized body err = %v, want ErrUnusableAnswer", err)
	}
	if strings.Contains(err.Error(), customKey) {
		t.Fatalf("oversized body error leaked API key: %q", err.Error())
	}
}

func TestAPIClientRedirectSecurityEdges(t *testing.T) {
	t.Parallel()

	const customKey = "custom-redirect-key"

	t.Run("refuses https to http scheme downgrade", func(t *testing.T) {
		t.Parallel()
		var plainHits atomic.Int32
		plainSrv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			plainHits.Add(1)
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(plainSrv.Close)

		tlsSrv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Redirect(w, r, plainSrv.URL+r.URL.Path, http.StatusFound)
		}))
		t.Cleanup(tlsSrv.Close)

		api := NewAPIClient(
			WithBaseURL(tlsSrv.URL),
			WithHTTPClient(tlsSrv.Client()),
			WithRateLimit(rate.Inf, 10),
		)
		api.SetAPIKey(customKey)

		// Isolate the scheme check directly using the exact allowedHost from
		// tlsSrv.URL so Host matches and only the https->http scheme downgrade
		// triggers rejection (rather than short-circuiting on a port mismatch).
		tlsURL, err := url.Parse(tlsSrv.URL)
		if err != nil {
			t.Fatalf("url.Parse(tlsSrv.URL): %v", err)
		}
		sameHostHTTPS := &http.Request{URL: &url.URL{Scheme: "https", Host: tlsURL.Host, Path: "/api/v1/json/123/lookupevent.php"}}
		if err := api.httpClient.CheckRedirect(sameHostHTTPS, []*http.Request{sameHostHTTPS}); err != nil {
			t.Fatalf("CheckRedirect(same host + https) = %v, want nil", err)
		}
		sameHostHTTP := &http.Request{URL: &url.URL{Scheme: "http", Host: tlsURL.Host, Path: "/api/v1/json/123/lookupevent.php"}}
		if err := api.httpClient.CheckRedirect(sameHostHTTP, []*http.Request{sameHostHTTPS}); err == nil {
			t.Fatalf("CheckRedirect(same host + http downgrade) = nil, want error")
		}

		// Also verify end-to-end redirect refusal and secret redaction.
		_, err = api.LookupEvent(context.Background(), "100300")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("scheme downgrade err = %v, want ErrUnavailable", err)
		}
		if strings.Contains(err.Error(), customKey) {
			t.Fatalf("scheme downgrade error leaked API key: %q", err.Error())
		}
		if plainHits.Load() != 0 {
			t.Fatalf("downgraded server received %d requests, want 0", plainHits.Load())
		}
	})

	t.Run("refuses same-host redirect with userinfo", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		var srv *httptest.Server
		srv = httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if hits.Add(1) == 1 {
				u, _ := url.Parse(srv.URL)
				u.User = url.UserPassword("user", "pass")
				u.Path = r.URL.Path
				http.Redirect(w, r, u.String(), http.StatusFound)
				return
			}
			w.WriteHeader(http.StatusOK)
		}))
		t.Cleanup(srv.Close)

		api := NewAPIClient(
			WithBaseURL(srv.URL),
			WithHTTPClient(srv.Client()),
			WithRateLimit(rate.Inf, 10),
		)
		api.SetAPIKey(customKey)

		_, err := api.LookupEvent(context.Background(), "100300")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("userinfo redirect err = %v, want ErrUnavailable", err)
		}
		if strings.Contains(err.Error(), customKey) {
			t.Fatalf("userinfo redirect error leaked API key: %q", err.Error())
		}
		if hits.Load() != 1 {
			t.Fatalf("hits = %d, want 1 (redirect should be refused before second request)", hits.Load())
		}
	})

	t.Run("stops same-host redirect loop after 5 hops", func(t *testing.T) {
		t.Parallel()
		var hits atomic.Int32
		srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			hits.Add(1)
			http.Redirect(w, r, r.URL.Path, http.StatusFound)
		}))
		t.Cleanup(srv.Close)

		api := NewAPIClient(
			WithBaseURL(srv.URL),
			WithHTTPClient(srv.Client()),
			WithRateLimit(rate.Inf, 10),
		)
		api.SetAPIKey(customKey)

		_, err := api.LookupEvent(context.Background(), "100300")
		if !errors.Is(err, ErrUnavailable) {
			t.Fatalf("redirect loop err = %v, want ErrUnavailable", err)
		}
		if strings.Contains(err.Error(), customKey) {
			t.Fatalf("redirect loop error leaked API key: %q", err.Error())
		}
		if hits.Load() != 5 {
			t.Fatalf("redirect loop hits = %d, want 5", hits.Load())
		}
	})
}

func TestSanitizeHTTPErrorRedactsEncodedAndNestedKeys(t *testing.T) {
	t.Parallel()

	if got := sanitizeHTTPError(nil, "custom-key"); got != "" {
		t.Fatalf("sanitizeHTTPError(nil) = %q, want empty", got)
	}

	const key = "key%with/slash+plus space"
	pathEsc := url.PathEscape(key)
	queryEsc := url.QueryEscape(key)

	nested := &url.Error{
		Op:  "Get",
		URL: "https://www.thesportsdb.com/api/v1/json/" + pathEsc + "/lookupevent.php",
		Err: &url.Error{
			Op:  "Get",
			URL: "https://www.thesportsdb.com/api/v1/json/" + pathEsc + "/redirect",
			Err: fmt.Errorf("dial failed for raw=%s path=%s query=%s", key, pathEsc, queryEsc),
		},
	}

	got := sanitizeHTTPError(nested, key)
	for _, needle := range []string{key, pathEsc, queryEsc, "<redacted>25"} {
		if strings.Contains(got, needle) {
			t.Fatalf("sanitizeHTTPError() = %q, must not contain %q", got, needle)
		}
	}
	if !strings.Contains(got, "<redacted>") {
		t.Fatalf("sanitizeHTTPError() = %q, want <redacted> placeholder", got)
	}
}

// Go's HTTP errors quote what the server sent, so a server that echoes the key
// chooses how it is encoded.
func TestAPIErrorsRedactKeyHoweverServerEncodesIt(t *testing.T) {
	t.Parallel()

	percentEncoded := func(s, format string) string {
		var b strings.Builder
		for i := range len(s) {
			fmt.Fprintf(&b, format, s[i])
		}
		return b.String()
	}
	for _, key := range []string{"98765432", "ab/cd+ef secret", `quo"te\slash`, "nyckel-åäö"} {
		for form, echo := range map[string]string{
			"raw":               key,
			"path escaped":      url.PathEscape(key),
			"query escaped":     url.QueryEscape(key),
			"lowercase escapes": strings.ToLower(url.PathEscape(key)),
			"all lowercase hex": percentEncoded(key, "%%%02x"),
			"all uppercase hex": percentEncoded(key, "%%%02X"),
			"uppercase":         strings.ToUpper(key),
		} {
			t.Run(key+"/"+form, func(t *testing.T) {
				t.Parallel()
				srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
					w.Header().Set("Location", "http://[invalid/"+echo+"/end")
					w.WriteHeader(http.StatusFound)
				}))
				t.Cleanup(srv.Close)
				api := NewAPIClient(WithBaseURL(srv.URL), WithHTTPClient(srv.Client()), WithRateLimit(rate.Inf, 1))
				api.SetAPIKey(key)

				_, err := api.LookupEvent(context.Background(), "100300")
				if !errors.Is(err, ErrUnavailable) {
					t.Fatalf("LookupEvent() err = %v, want ErrUnavailable", err)
				}
				if !strings.Contains(err.Error(), "/<redacted>/end") {
					t.Errorf("key is not redacted in %q", err)
				}
			})
		}
	}
}

func TestSanitizeHTTPErrorWithholdsMessageForUnusableKey(t *testing.T) {
	t.Parallel()

	for _, key := range []string{strings.Repeat("long key ", 1000), "not utf-8 \xed"} {
		if got := sanitizeHTTPError(errors.New("bad header "+key), key); strings.Contains(got, key[:5]) {
			t.Errorf("sanitizeHTTPError() leaked a %d byte key", len(key))
		}
	}
	longest := strings.Repeat("é", 512)
	if got := sanitizeHTTPError(errors.New("bad header "+longest), longest); got != "bad header <redacted>" {
		t.Errorf("sanitizeHTTPError() with a 1024 byte key = %q", got)
	}
}

func TestParseRetryAfterCapsOverflow(t *testing.T) {
	t.Parallel()

	now := time.Date(2026, 6, 1, 12, 0, 0, 0, time.UTC)
	tests := []struct {
		name   string
		header string
		want   time.Duration
	}{
		{"empty fallback", "", defaultRateLimitPause},
		{"invalid fallback", "not-a-duration", defaultRateLimitPause},
		{"zero floor", "0", minRateLimitPause},
		{"negative floor", "-10", minRateLimitPause},
		{"normal seconds", "30", 30 * time.Second},
		{"overflow boundary seconds", "9223372037", maxRateLimitPause},
		{"max int64 seconds", "9223372036854775807", maxRateLimitPause},
		{"far future http date", now.Add(24 * time.Hour).Format(http.TimeFormat), maxRateLimitPause},
		{"past http date", now.Add(-time.Minute).Format(http.TimeFormat), minRateLimitPause},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()
			got := parseRetryAfter(tt.header, now, minRateLimitPause, defaultRateLimitPause)
			if got != tt.want {
				t.Fatalf("parseRetryAfter(%q) = %s, want %s", tt.header, got, tt.want)
			}
		})
	}
}
