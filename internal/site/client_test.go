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
	"testing"
	"time"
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
