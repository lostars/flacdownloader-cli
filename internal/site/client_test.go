package site

import (
	"context"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"flacdownloader/internal/config"
)

var testNow = time.Date(2026, time.January, 1, 12, 0, 0, 0, time.UTC)

type roundTripFunc func(*http.Request) (*http.Response, error)

func (f roundTripFunc) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

type exchange struct {
	method, address string
	token           string
	status          int
	reply           string
	headers         http.Header
	check           func(*http.Request)
}

func script(t *testing.T, requests ...exchange) *Client {
	t.Helper()
	index := 0
	client := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if index >= len(requests) {
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
		}
		step := requests[index]
		index++
		if r.Method != step.method || r.URL.String() != step.address {
			t.Fatalf("request %d = %s %s, want %s %s", index, r.Method, r.URL, step.method, step.address)
		}
		if got := r.Header.Get("X-DL-Token"); got != step.token {
			t.Fatalf("token header = %q, want %q", got, step.token)
		}
		if step.method == http.MethodPost && (r.Header.Get("Content-Type") != "application/json" || r.Header.Get("Origin") != mainURL) {
			t.Fatalf("POST headers = %v", r.Header)
		}
		if step.check != nil {
			step.check(r)
		}
		status := step.status
		if status == 0 {
			status = 200
		}
		return &http.Response{StatusCode: status, Header: step.headers, Body: io.NopCloser(strings.NewReader(step.reply)), ContentLength: int64(len(step.reply))}, nil
	})}, 0)
	client.now = func() time.Time { return testNow }
	t.Cleanup(func() {
		if index != len(requests) {
			t.Errorf("%d of %d requests made", index, len(requests))
		}
	})
	return client
}

func body(t *testing.T, r *http.Request) map[string]any {
	t.Helper()
	defer func() { _ = r.Body.Close() }()
	values := make(map[string]any)
	if err := json.NewDecoder(r.Body).Decode(&values); err != nil {
		t.Fatal(err)
	}
	return values
}

func withQuery(location string, values url.Values) string {
	return location + "?" + values.Encode()
}

func grant(at time.Time) string {
	return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:example", at.Unix()))) + ".test-signature"
}

func TestPrepare(t *testing.T) {
	ctx := t.Context()
	g := grant(testNow.Add(time.Minute))
	t.Run("exchange", func(t *testing.T) {
		c := script(t, exchange{method: "POST", address: mainURL + "/prepare", reply: `{"t":"permit","quedan":0}`, check: func(r *http.Request) {
			if got := body(t, r); !reflect.DeepEqual(got, map[string]any{"sp": g}) {
				t.Fatalf("body = %v", got)
			}
		}})
		p, err := c.Prepare(ctx, "  "+g+"\n")
		if err != nil || p.Token != "permit" || p.Remaining == nil || *p.Remaining != 0 {
			t.Fatalf("permit = %+v, err = %v", p, err)
		}
	})
	for _, tc := range []struct {
		name, response string
		status         int
		headers        http.Header
		credential     bool
		challenged     bool
	}{
		{name: "rejected credential", response: `{"error":"challenge_failed"}`, status: 403, credential: true},
		{name: "quota exhausted business error", response: `{"error":"quota_exceeded"}`, status: 403, credential: true},
		{name: "unauthorized", response: `{}`, status: 401, credential: true},
		{name: "forbidden", response: `<html>blocked</html>`, status: 403},
		{name: "cloudflare", response: `<html>challenge</html>`, status: 403,
			headers: http.Header{"Cf-Mitigated": {"challenge"}}, challenged: true},
		{name: "throttled", response: `{"error":"too_many"}`, status: 429},
		{name: "server error", response: `{}`, status: 503},
		{name: "empty token", response: `{"t":""}`, status: 200},
		{name: "invalid payload", response: `<html>blocked</html>`, status: 200},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := script(t, exchange{method: "POST", address: mainURL + "/prepare", status: tc.status, reply: tc.response, headers: tc.headers})
			p, err := c.Prepare(ctx, g)
			if err == nil || p.Token != "" || errors.Is(err, ErrCredential) != tc.credential {
				t.Fatalf("permit = %+v, err = %v", p, err)
			}
			if tc.status != 200 {
				var response *HTTPError
				if !errors.As(err, &response) || response.Status != tc.status || response.Endpoint != "/prepare" || response.Challenged != tc.challenged {
					t.Fatalf("lost HTTP diagnostics: %v", err)
				}
				if tc.status == 429 && !response.RetryAt.Equal(testNow.Add(2*time.Minute)) {
					t.Fatalf("rate limit retry time = %v", response.RetryAt)
				}
			}
		})
	}
	t.Run("local invalid or expired", func(t *testing.T) {
		c := script(t)
		for _, invalid := range []string{"", "bad", grant(testNow)} {
			if _, err := c.Prepare(ctx, invalid); !errors.Is(err, ErrCredential) {
				t.Fatal(err)
			}
		}
	})
}

func TestPacingRetryAfterAndCancel(t *testing.T) {
	ctx := t.Context()
	now := testNow
	c := script(t,
		exchange{method: "GET", address: mainURL + "/api/maintenance", reply: `{"enabled":false}`},
		exchange{method: "GET", address: mainURL + "/api/maintenance", status: 429, headers: http.Header{"Retry-After": {"3"}}},
		exchange{method: "GET", address: mainURL + "/api/maintenance", reply: `{"enabled":true}`},
	)
	c.interval = time.Second
	c.now = func() time.Time { return now }
	var waits []time.Duration
	c.wait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		now = now.Add(d)
		return ctx.Err()
	}
	if enabled, err := c.Maintenance(ctx); enabled || err != nil {
		t.Fatalf("enabled = %v, err = %v", enabled, err)
	}
	if _, err := c.Maintenance(ctx); err == nil {
		t.Fatal("expected 429")
	}
	short, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := c.Maintenance(short); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation = %v", err)
	}
	if enabled, err := c.Maintenance(ctx); !enabled || err != nil {
		t.Fatalf("enabled = %v, err = %v", enabled, err)
	}
	if !reflect.DeepEqual(waits, []time.Duration{time.Second, 3 * time.Second}) {
		t.Fatalf("waits = %v", waits)
	}
	date := now.Add(55 * time.Second)
	if got := c.rateLimited("host", date.Format(http.TimeFormat)); !got.Equal(date) {
		t.Fatalf("HTTP date = %v", got)
	}
	if c.rateLimited("other", "").Sub(now) != 2*time.Minute || c.rateLimited("other", "").Sub(now) != 4*time.Minute {
		t.Fatal("fallback cooldown did not grow")
	}
}

func TestRequestRedirectsDoNotSendPermitOrBodyToAnotherHost(t *testing.T) {
	for _, path := range []string{"/prepare", "/qobuz-asset"} {
		t.Run(path, func(t *testing.T) {
			redirect := http.Header{"Location": {"https://other.example/download"}}
			wantToken := ""
			if path == "/qobuz-asset" {
				wantToken = "p"
			}
			c := script(t, exchange{method: "POST", address: mainURL + path, status: 307, headers: redirect, token: wantToken})
			err := c.json(t.Context(), mainURL, http.MethodPost, path, path, nil, wantToken, map[string]string{"sp": "fake"}, nil)
			var failure *HTTPError
			if !errors.As(err, &failure) || failure.Status != 307 {
				t.Fatal(err)
			}
		})
	}
}

func TestPrepareWithByPassServerSerializesRefreshAndSharesGrant(t *testing.T) {
	fresh := grant(testNow.Add(time.Hour))
	var turnstileCalls, renewCalls, prepareCalls atomic.Int32
	c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://bypass.example/turnstile":
			turnstileCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"cf-tok","user_agent":"ua"}`))}, nil
		case mainURL + "/prepare":
			payload := body(t, r)
			if payload["renovar"] == true {
				renewCalls.Add(1)
				reply := fmt.Sprintf(`{"sp":%q}`, fresh)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(reply))}, nil
			}
			if payload["sp"] != fresh {
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_sp"}`))}, nil
			}
			prepareCalls.Add(1)
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"permit","quedan":5}`))}, nil
		default:
			t.Fatalf("unexpected request %s %s", r.Method, r.URL)
			return nil, nil
		}
	})}, 0)
	c.now = func() time.Time { return testNow }

	staleCfg := config.Defaults()
	staleCfg.FDSP = grant(testNow.Add(-time.Minute))
	staleCfg.CFBypassForScrapingServer = "https://bypass.example"
	staleCfg.CFBypassForScrapingServerToken = "secret"

	const workers = 6
	var wg sync.WaitGroup
	start := make(chan struct{})
	results := make([]Permit, workers)
	errs := make([]error, workers)
	for i := range workers {
		wg.Go(func() {
			<-start
			results[i], errs[i] = c.PrepareWithByPassServer(t.Context(), staleCfg)
		})
	}
	close(start)
	wg.Wait()

	for i := range workers {
		if errs[i] != nil || results[i].Token != "permit" || results[i].Grant != fresh {
			t.Fatalf("worker %d = (%+v, %v), want grant %q", i, results[i], errs[i], fresh)
		}
	}
	if turnstileCalls.Load() != 1 || renewCalls.Load() != 1 || prepareCalls.Load() != workers {
		t.Fatalf("unexpected calls: turnstile=%d renew=%d prepare=%d", turnstileCalls.Load(), renewCalls.Load(), prepareCalls.Load())
	}

	// Subsequent calls with a stale config snapshot reuse the shared grant without refreshing again.
	permit, err := c.PrepareWithByPassServer(t.Context(), staleCfg)
	if err != nil || permit.Grant != fresh || turnstileCalls.Load() != 1 || renewCalls.Load() != 1 {
		t.Fatalf("subsequent call = (%+v, %v), turnstile=%d renew=%d", permit, err, turnstileCalls.Load(), renewCalls.Load())
	}

	// Manual SetGrant overrides the shared grant for subsequent calls.
	manual := grant(testNow.Add(2 * time.Hour))
	wg.Add(2)
	go func() {
		defer wg.Done()
		c.SetGrant(manual)
	}()
	go func() {
		defer wg.Done()
		_, _ = c.PrepareWithByPassServer(t.Context(), staleCfg)
	}()
	wg.Wait()
}

func TestPrepareWithByPassServerHandlesEmptyTokenAndRejectedUnexpiredGrant(t *testing.T) {
	t.Run("empty turnstile token returns error", func(t *testing.T) {
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			if r.URL.String() != "https://bypass.example/turnstile" {
				t.Fatalf("unexpected request %s", r.URL)
			}
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":""}`))}, nil
		})}, 0)
		c.now = func() time.Time { return testNow }
		cfg := config.Defaults()
		cfg.CFBypassForScrapingServer = "https://bypass.example"
		if _, err := c.PrepareWithByPassServer(t.Context(), cfg); err == nil {
			t.Fatal("expected error for empty turnstile token")
		}
	})

	t.Run("rejected unexpired config grant refreshes via bypass", func(t *testing.T) {
		revoked := grant(testNow.Add(time.Hour))
		fresh := grant(testNow.Add(2 * time.Hour))
		var turnstileCalls atomic.Int32
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.String() {
			case "https://bypass.example/turnstile":
				turnstileCalls.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"cf-tok","user_agent":"ua"}`))}, nil
			case mainURL + "/prepare":
				payload := body(t, r)
				if payload["renovar"] == true {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, fresh)))}, nil
				}
				if payload["sp"] == revoked {
					return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_sp"}`))}, nil
				}
				if payload["sp"] == fresh {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"ok-permit","quedan":9}`))}, nil
				}
				t.Fatalf("unexpected sp %v", payload["sp"])
				return nil, nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})}, 0)
		c.now = func() time.Time { return testNow }
		cfg := config.Defaults()
		cfg.FDSP = revoked
		cfg.CFBypassForScrapingServer = "https://bypass.example"
		permit, err := c.PrepareWithByPassServer(t.Context(), cfg)
		if err != nil || permit.Token != "ok-permit" || permit.Grant != fresh || turnstileCalls.Load() != 1 {
			t.Fatalf("permit=%+v err=%v turnstile=%d", permit, err, turnstileCalls.Load())
		}
	})

	t.Run("remaining zero lazily triggers direct bypass refresh on next call", func(t *testing.T) {
		initial := grant(testNow.Add(time.Hour))
		fresh := grant(testNow.Add(2 * time.Hour))
		var oldPrepareCalls, turnstileCalls atomic.Int32
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.String() {
			case "https://bypass.example/turnstile":
				turnstileCalls.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"cf-tok","user_agent":"ua"}`))}, nil
			case mainURL + "/prepare":
				payload := body(t, r)
				if payload["renovar"] == true {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, fresh)))}, nil
				}
				if payload["sp"] == initial {
					oldPrepareCalls.Add(1)
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"last-permit","quedan":0}`))}, nil
				}
				if payload["sp"] == fresh {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"fresh-permit","quedan":99}`))}, nil
				}
				t.Fatalf("unexpected sp %v", payload["sp"])
				return nil, nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})}, 0)
		c.now = func() time.Time { return testNow }
		cfg := config.Defaults()
		cfg.FDSP = initial
		cfg.CFBypassForScrapingServer = "https://bypass.example"

		// Call 1 consumes the last quota (quedan=0) and succeeds.
		p1, err := c.PrepareWithByPassServer(t.Context(), cfg)
		if err != nil || p1.Token != "last-permit" || p1.Remaining == nil || *p1.Remaining != 0 || turnstileCalls.Load() != 0 {
			t.Fatalf("first call = (%+v, %v), turnstile=%d", p1, err, turnstileCalls.Load())
		}
		// Call 2 skips calling /prepare with the exhausted grant and refreshes lazily via bypass.
		p2, err := c.PrepareWithByPassServer(t.Context(), cfg)
		if err != nil || p2.Token != "fresh-permit" || p2.Grant != fresh || p2.Remaining == nil || *p2.Remaining != 99 ||
			oldPrepareCalls.Load() != 1 || turnstileCalls.Load() != 1 {
			t.Fatalf("second call = (%+v, %v), oldPrepares=%d turnstile=%d", p2, err, oldPrepareCalls.Load(), turnstileCalls.Load())
		}
	})

	t.Run("403 business error on prepare triggers bypass refresh", func(t *testing.T) {
		exhausted := grant(testNow.Add(time.Hour))
		fresh := grant(testNow.Add(2 * time.Hour))
		var turnstileCalls atomic.Int32
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			switch r.URL.String() {
			case "https://bypass.example/turnstile":
				turnstileCalls.Add(1)
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"cf-tok","user_agent":"ua"}`))}, nil
			case mainURL + "/prepare":
				payload := body(t, r)
				if payload["renovar"] == true {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, fresh)))}, nil
				}
				if payload["sp"] == exhausted {
					return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"quota_exhausted"}`))}, nil
				}
				if payload["sp"] == fresh {
					return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"fresh-permit","quedan":99}`))}, nil
				}
				t.Fatalf("unexpected sp %v", payload["sp"])
				return nil, nil
			default:
				t.Fatalf("unexpected request %s", r.URL)
				return nil, nil
			}
		})}, 0)
		c.now = func() time.Time { return testNow }
		cfg := config.Defaults()
		cfg.FDSP = exhausted
		cfg.CFBypassForScrapingServer = "https://bypass.example"

		p, err := c.PrepareWithByPassServer(t.Context(), cfg)
		if err != nil || p.Token != "fresh-permit" || p.Grant != fresh || turnstileCalls.Load() != 1 {
			t.Fatalf("permit = (%+v, %v), turnstile=%d", p, err, turnstileCalls.Load())
		}
	})
}

func TestCheckBypass(t *testing.T) {
	t.Run("200 health reachable with auth token", func(t *testing.T) {
		var gotMethod, gotURL, gotToken string
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			gotMethod = r.Method
			gotURL = r.URL.String()
			gotToken = r.Header.Get("x-auth-token")
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"status":"ok"}`))}, nil
		})}, 0)
		if err := c.CheckBypass(t.Context(), "https://bypass.example/", "secret-token"); err != nil {
			t.Fatalf("CheckBypass() = %v, want nil", err)
		}
		if gotMethod != http.MethodGet || gotURL != "https://bypass.example/health" || gotToken != "secret-token" {
			t.Fatalf("probe = (%s %s token=%q)", gotMethod, gotURL, gotToken)
		}
	})

	t.Run("404 or 400 without health route still counts as reachable", func(t *testing.T) {
		for _, status := range []int{http.StatusNotFound, http.StatusBadRequest, http.StatusMethodNotAllowed} {
			c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
				if r.URL.Path != "/health" {
					t.Fatalf("should only probe /health, got %s", r.URL.Path)
				}
				return &http.Response{StatusCode: status, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
			})}, 0)
			if err := c.CheckBypass(t.Context(), "http://127.0.0.1:8000", ""); err != nil {
				t.Fatalf("status %d: CheckBypass() = %v, want nil", status, err)
			}
		}
	})

	t.Run("401 unauthorized fails check", func(t *testing.T) {
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(`{}`))}, nil
		})}, 0)
		if err := c.CheckBypass(t.Context(), "http://127.0.0.1:8000", "wrong"); err == nil {
			t.Fatal("expected error for 401")
		}
	})

	t.Run("5xx unavailable fails check", func(t *testing.T) {
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return &http.Response{StatusCode: http.StatusBadGateway, Body: io.NopCloser(strings.NewReader(``))}, nil
		})}, 0)
		if err := c.CheckBypass(t.Context(), "http://127.0.0.1:8000", ""); err == nil {
			t.Fatal("expected error for 502")
		}
	})

	t.Run("network error fails check", func(t *testing.T) {
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			return nil, errors.New("connection refused")
		})}, 0)
		if err := c.CheckBypass(t.Context(), "http://127.0.0.1:8000", ""); err == nil {
			t.Fatal("expected error for connection refused")
		}
	})

	t.Run("invalid URL fails without network call", func(t *testing.T) {
		called := false
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			called = true
			return nil, nil
		})}, 0)
		for _, bad := range []string{"", "not-a-url", "ftp://bypass.example", "http://"} {
			if err := c.CheckBypass(t.Context(), bad, ""); err == nil {
				t.Fatalf("expected error for invalid URL %q", bad)
			}
		}
		if called {
			t.Fatal("invalid URL should not trigger network request")
		}
	})

	t.Run("does not follow redirects", func(t *testing.T) {
		var calls int
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			calls++
			return &http.Response{
				StatusCode: http.StatusFound,
				Header:     http.Header{"Location": {"https://other.example/leak"}},
				Body:       io.NopCloser(strings.NewReader("")),
			}, nil
		})}, 0)
		if err := c.CheckBypass(t.Context(), "https://bypass.example", "secret"); err != nil {
			t.Fatalf("CheckBypass() = %v, want nil", err)
		}
		if calls != 1 {
			t.Fatalf("calls = %d, want 1", calls)
		}
	})
}

func TestRejectedGrantsDoNotResurrectStaleConfigFDSP(t *testing.T) {
	mkGrant := func(tag string) string {
		return base64.RawURLEncoding.EncodeToString([]byte(fmt.Sprintf("%d:192.0.2.1:%s", time.Now().Add(time.Hour).Unix(), tag))) + "." + tag
	}
	g1 := mkGrant("g1")
	g2 := mkGrant("g2")
	g3 := mkGrant("g3")
	var turnstileCalls int
	c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		switch r.URL.String() {
		case "https://bypass.example/turnstile":
			turnstileCalls++
			return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"token":"tok","user_agent":"ua"}`))}, nil
		case mainURL + "/prepare":
			var body map[string]any
			_ = json.NewDecoder(r.Body).Decode(&body)
			if body["renovar"] == true {
				sp := g2
				if turnstileCalls >= 2 {
					sp = g3
				}
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(fmt.Sprintf(`{"sp":%q}`, sp)))}, nil
			}
			sp, _ := body["sp"].(string)
			switch sp {
			case g1:
				return &http.Response{StatusCode: http.StatusForbidden, Body: io.NopCloser(strings.NewReader(`{"error":"invalid_sp"}`))}, nil
			case g2:
				// G2 works once with remaining=0, so client invalidates G2 after this call.
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"p2","quedan":0}`))}, nil
			case g3:
				return &http.Response{StatusCode: http.StatusOK, Body: io.NopCloser(strings.NewReader(`{"t":"p3","quedan":5}`))}, nil
			default:
				t.Fatalf("unexpected sp %q", sp)
			}
		}
		t.Fatalf("unexpected request %s", r.URL)
		return nil, nil
	})}, 0)

	// Stale cfg still holds G1 across both calls.
	cfg := config.Config{FDSP: g1, CFBypassForScrapingServer: "https://bypass.example"}
	p1, err := c.PrepareWithByPassServer(t.Context(), cfg)
	if err != nil || p1.Token != "p2" || p1.Grant != g2 {
		t.Fatalf("first prepare = (%+v, %v), want token p2 with g2", p1, err)
	}
	// Second round: G2 was invalidated; G1 must stay rejected so client refreshes to G3 instead of resurrecting G1.
	p2, err := c.PrepareWithByPassServer(t.Context(), cfg)
	if err != nil || p2.Token != "p3" || p2.Grant != g3 {
		t.Fatalf("second prepare = (%+v, %v), want token p3 with g3", p2, err)
	}
	if turnstileCalls != 2 {
		t.Fatalf("turnstileCalls = %d, want 2", turnstileCalls)
	}
}

func TestBypass401IsNotSiteCredentialErrorAndOmitsEmptyTokenHeader(t *testing.T) {
	var sawHeader bool
	c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
		if _, ok := r.Header["X-Auth-Token"]; ok {
			sawHeader = true
		}
		return &http.Response{StatusCode: http.StatusUnauthorized, Body: io.NopCloser(strings.NewReader(`{"error":"unauthorized"}`))}, nil
	})}, 0)
	cfg := config.Config{CFBypassForScrapingServer: "https://bypass.example"}
	_, err := c.PrepareWithByPassServer(t.Context(), cfg)
	if err == nil {
		t.Fatal("expected error on bypass 401")
	}
	if errors.Is(err, ErrCredential) {
		t.Fatalf("bypass 401 must not masquerade as site ErrCredential: %v", err)
	}
	if sawHeader {
		t.Fatal("empty bypass token should not send x-auth-token header")
	}
}

func TestQueueAndJSONPreserveContextCanceledAndDrainBodies(t *testing.T) {
	t.Run("Queue canceled before send does not wrap ErrUncertain", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		var transportCalled bool
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			transportCalled = true
			return nil, context.Canceled
		})}, 0)
		_, err := c.Queue(ctx, Permit{Token: "t"}, Track{ID: "1", Source: Qobuz}, Format{ID: "6"})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) || transportCalled {
			t.Fatalf("pre-send cancel err=%v transportCalled=%v, want plain context.Canceled", err, transportCalled)
		}
	})

	t.Run("Queue canceled while waiting rate-limit does not wrap ErrUncertain", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			t.Fatal("transport should not be invoked when canceled during pacing wait")
			return nil, nil
		})}, time.Second)
		c.budgets["flacdownloader.com"] = budget{next: time.Now().Add(time.Minute)}
		c.wait = func(ctx context.Context, _ time.Duration) error {
			cancel()
			return ctx.Err()
		}
		_, err := c.Queue(ctx, Permit{Token: "t"}, Track{ID: "1", Source: Qobuz}, Format{ID: "6"})
		if !errors.Is(err, context.Canceled) || errors.Is(err, ErrUncertain) {
			t.Fatalf("pacing-wait cancel err=%v, want plain context.Canceled without ErrUncertain", err)
		}
	})

	t.Run("Queue canceled in-flight wraps both ErrUncertain and context.Canceled", func(t *testing.T) {
		ctx, cancel := context.WithCancel(t.Context())
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			cancel()
			return nil, context.Canceled
		})}, 0)
		_, err := c.Queue(ctx, Permit{Token: "t"}, Track{ID: "1", Source: Qobuz}, Format{ID: "6"})
		if !errors.Is(err, ErrUncertain) || !errors.Is(err, context.Canceled) {
			t.Fatalf("in-flight Queue cancel err = %v, want ErrUncertain and context.Canceled", err)
		}
	})

	t.Run("RateLimited caps huge Retry-After seconds and far-future dates", func(t *testing.T) {
		c := New(nil, 0)
		c.now = func() time.Time { return testNow }
		wantCap := testNow.Add(maxRateLimitCooldown)
		if got := c.rateLimited("a.example", "999999999"); !got.Equal(wantCap) {
			t.Fatalf("huge seconds Retry-After = %v, want cap %v", got, wantCap)
		}
		farFuture := testNow.Add(365 * 24 * time.Hour).UTC().Format(http.TimeFormat)
		if got := c.rateLimited("b.example", farFuture); !got.Equal(wantCap) {
			t.Fatalf("far-future date Retry-After = %v, want cap %v", got, wantCap)
		}
	})

	t.Run("refreshGrant short negative cache avoids hammering failing bypass", func(t *testing.T) {
		now := testNow
		var turnstileHits int
		c := New(&http.Client{Transport: roundTripFunc(func(r *http.Request) (*http.Response, error) {
			turnstileHits++
			return &http.Response{StatusCode: http.StatusInternalServerError, Body: io.NopCloser(strings.NewReader(`{"error":"boom"}`))}, nil
		})}, 0)
		c.now = func() time.Time { return now }
		cfg := config.Config{CFBypassForScrapingServer: "https://bypass.example"}
		if _, err := c.PrepareWithByPassServer(t.Context(), cfg); err == nil {
			t.Fatal("expected first refresh failure")
		}
		if _, err := c.PrepareWithByPassServer(t.Context(), cfg); err == nil {
			t.Fatal("expected cached refresh failure")
		}
		if turnstileHits != 1 {
			t.Fatalf("negative cache should prevent immediate repeat turnstile hit, got %d", turnstileHits)
		}
		now = now.Add(refreshFailCooldown + time.Second)
		_, _ = c.PrepareWithByPassServer(t.Context(), cfg)
		if turnstileHits != 2 {
			t.Fatalf("after cooldown refresh should retry, got %d hits", turnstileHits)
		}
	})

	t.Run("AlbumID trims whitespace and rejects CRLF", func(t *testing.T) {
		if id, err := AlbumID("  abc123  "); err != nil || id != "abc123" {
			t.Fatalf("AlbumID trim = (%q, %v)", id, err)
		}
		if id, err := AlbumID("https://open.qobuz.com./ALBUM/xyz999"); err != nil || id != "xyz999" {
			t.Fatalf("AlbumID trailing dot & uppercase path = (%q, %v)", id, err)
		}
		if _, err := AlbumID("abc\r\n123"); err == nil {
			t.Fatal("AlbumID should reject CRLF")
		}
	})
}
