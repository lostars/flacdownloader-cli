package site

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand/v2"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"

	"flacdownloader/internal/config"
)

const (
	mainURL   = "https://flacdownloader.com"
	filesURL  = "https://dl.flacdownloader.com"
	deezerURL = "https://api.deezer.com"
)

var (
	ErrCredential = errors.New("站点凭证需要更新")
	ErrDelivery   = errors.New("站点未提供直达资源")
	ErrUncertain  = errors.New("队列提交结果未知")
)

type HTTPError struct {
	Status     int
	Code       string
	Endpoint   string
	RetryAt    time.Time
	Challenged bool
}

func (e *HTTPError) Error() string {
	if e.Challenged {
		return fmt.Sprintf("站点接口 %s 遇到 Cloudflare 验证（HTTP %d）", e.Endpoint, e.Status)
	}
	if e.Status == http.StatusTooManyRequests {
		return fmt.Sprintf("站点限流，可在 %s 后重试", e.RetryAt.Local().Format("15:04:05"))
	}
	if e.Code == "solo_aac" {
		return "TIDAL 此曲仅提供 AAC"
	}
	if e.Is(ErrCredential) {
		return fmt.Sprintf("站点接口 %s 拒绝凭证（HTTP %d，%s）", e.Endpoint, e.Status, strings.ToLower(e.Code))
	}
	return fmt.Sprintf("站点接口 %s 返回 HTTP %d", e.Endpoint, e.Status)
}

func (e *HTTPError) Is(target error) bool {
	if target != ErrCredential || e.Challenged {
		return false
	}
	switch strings.ToLower(e.Code) {
	case "challenge_failed", "invalid_token", "token_expired", "expired_token", "invalid_sp", "session_expired":
		return true
	default:
		return false
	}
}

type budget struct {
	next    time.Time
	until   time.Time
	backoff time.Duration
}

type Client struct {
	http        *http.Client
	audio       *http.Client
	transfers   *mediaTransport
	interval    time.Duration
	now         func() time.Time
	wait        func(context.Context, time.Duration) error
	mu          sync.Mutex
	budgets     map[string]budget
	prepareGate chan struct{}
	grant       string
}

func New(httpClient *http.Client, interval time.Duration) *Client {
	cfg := config.Defaults()
	return NewWithDownloadLimits(httpClient, interval, cfg.SiteDownloadConcurrency, cfg.SourceDownloadConcurrency)
}

func NewWithDownloadLimits(httpClient *http.Client, interval time.Duration, siteLimit, sourceLimit int) *Client {
	if httpClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		// wait for Cloudflare solver response
		transport.ResponseHeaderTimeout = 60 * time.Second
		transport.DisableCompression = true
		httpClient = &http.Client{Transport: transport}
	}
	client := *httpClient
	client.CheckRedirect = func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 || !validHTTPS(req.URL) {
			return http.ErrUseLastResponse
		}
		initial := via[0]
		if !strings.EqualFold(req.URL.Host, initial.URL.Host) &&
			(initial.Method != http.MethodGet || initial.Header.Get("X-DL-Token") != "" ||
				initial.URL.Hostname() == "flacdownloader.com" || initial.URL.Hostname() == "api.deezer.com") {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	}
	c := &Client{http: &client, interval: interval, now: time.Now, wait: sleep,
		budgets: make(map[string]budget), prepareGate: make(chan struct{}, 1)}
	audio := client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.transfers = &mediaTransport{
		base: base, take: c.take,
		site:   mediaSlots{permits: make(chan struct{}, siteLimit)},
		source: mediaSlots{permits: make(chan struct{}, sourceLimit)},
	}
	audio.Transport = c.transfers
	c.audio = &audio
	return c
}

func validHTTPS(u *url.URL) bool {
	if u.Scheme != "https" || u.Hostname() == "" || u.User != nil || (u.Port() != "" && u.Port() != "443") {
		return false
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	return net.ParseIP(host) == nil && strings.Contains(host, ".") &&
		!strings.HasSuffix(host, ".localhost") && !strings.HasSuffix(host, ".local") &&
		!strings.HasSuffix(host, ".internal")
}

func sleep(ctx context.Context, d time.Duration) error {
	timer := time.NewTimer(d)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

func (c *Client) take(ctx context.Context, host string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		b := c.budgets[host]
		now := c.now()
		if delay := maxTime(b.next, b.until).Sub(now); delay > 0 {
			c.mu.Unlock()
			if err := c.wait(ctx, delay); err != nil {
				return err
			}
			continue
		}
		b.next = now.Add(c.interval)
		c.budgets[host] = b
		c.mu.Unlock()
		return nil
	}
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func (c *Client) rateLimited(host, value string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.budgets[host]
	now := c.now()
	var until time.Time
	if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32); err == nil && seconds >= 0 {
		until = now.Add(time.Duration(seconds) * time.Second)
	} else if date, err := http.ParseTime(value); err == nil {
		until = maxTime(date, now)
	} else {
		b.backoff = min(max(2*time.Minute, 2*b.backoff), 30*time.Minute)
		until = now.Add(b.backoff)
	}
	b.until = maxTime(b.until, until)
	c.budgets[host] = b
	return b.until
}

func budgetHost(host string) string {
	if IsSiteHost(host) {
		return "flacdownloader.com"
	}
	return host
}

func (c *Client) resetBackoff(host string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.budgets[host]
	b.backoff = 0
	c.budgets[host] = b
}

func (c *Client) json(ctx context.Context, base, method, endpoint, route string, q url.Values, token string, input, output any, headers ...map[string]string) error {
	var data []byte
	if input != nil {
		var err error
		if data, err = json.Marshal(input); err != nil {
			return err
		}
	}
	attempts := 1
	if method == http.MethodGet {
		attempts = 3
	}
	for attempt := range attempts {
		if attempt > 0 {
			backoff := (500 << (attempt - 1)) + rand.IntN(150)
			if err := c.wait(ctx, time.Duration(backoff)*time.Millisecond); err != nil {
				return err
			}
		}
		retry, err := c.jsonOnce(ctx, base, method, endpoint, route, q, token, data, output, headers...)
		if !retry || attempt+1 == attempts {
			return err
		}
	}
	return nil
}

func (c *Client) jsonOnce(ctx context.Context, base, method, endpoint, route string, q url.Values, token string, data []byte, output any, headers ...map[string]string) (bool, error) {
	requestURL := base + route
	if len(q) > 0 {
		requestURL += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewReader(data))
	if err != nil {
		return false, fmt.Errorf("无法构造站点请求 %s", endpoint)
	}
	host := budgetHost(req.URL.Hostname())
	if err := c.take(ctx, host); err != nil {
		return false, err
	}
	requestCtx, cancel := context.WithTimeout(ctx, 25*time.Second)
	defer cancel()
	req = req.WithContext(requestCtx)
	req.Header.Set("Accept", "application/json")
	if len(data) > 0 {
		req.Header.Set("Content-Type", "application/json")
		if base == mainURL {
			req.Header.Set("Origin", mainURL)
		}
	}

	if token != "" && base == mainURL {
		req.Header.Set("X-DL-Token", token)
	}
	for _, extra := range headers {
		if len(extra) == 0 {
			continue
		}
		for name, value := range extra {
			req.Header.Set(name, value)
		}
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return true, fmt.Errorf("连接站点接口 %s 失败", endpoint)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Cf-Mitigated") == "challenge" {
		return false, &HTTPError{Status: resp.StatusCode, Endpoint: endpoint, Challenged: true}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		return false, &HTTPError{Status: resp.StatusCode, Endpoint: endpoint, RetryAt: c.rateLimited(host, resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var body struct{ Error string }
		_ = json.NewDecoder(io.LimitReader(resp.Body, 16384)).Decode(&body)
		return resp.StatusCode >= 500, &HTTPError{Status: resp.StatusCode, Code: body.Error, Endpoint: endpoint}
	}
	c.resetBackoff(host)
	if output == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		return false, nil
	}
	var body json.RawMessage
	if err := json.NewDecoder(io.LimitReader(resp.Body, 8<<20)).Decode(&body); err != nil {
		return false, fmt.Errorf("站点接口 %s 返回无效数据", endpoint)
	}
	var status struct{ Error string }
	_ = json.Unmarshal(body, &status)
	if status.Error != "" && !strings.Contains(endpoint, "/jobs/") && endpoint != "/status/{id}" {
		return false, &HTTPError{Status: resp.StatusCode, Code: status.Error, Endpoint: endpoint}
	}
	if err := json.Unmarshal(body, output); err != nil {
		return false, fmt.Errorf("站点接口 %s 返回未识别的数据结构", endpoint)
	}
	return false, nil
}

type Permit struct {
	Token     string `json:"t"`
	Remaining *int   `json:"quedan"`
	Grant     string `json:"-"`
}

func (c *Client) Prepare(ctx context.Context, grant string) (Permit, error) {
	var out Permit
	exp, err := config.Expiry(grant)
	if err != nil || !exp.After(c.now()) {
		return Permit{}, ErrCredential
	}
	err = c.json(ctx, mainURL, http.MethodPost, "/prepare", "/prepare", nil, "",
		map[string]string{"sp": strings.TrimSpace(grant)}, &out)
	if err != nil {
		return Permit{}, protectedError(err)
	}
	if out.Token == "" {
		return Permit{}, errors.New("站点未返回下载令牌")
	}
	out.Grant = grant
	return out, nil
}

func (c *Client) SetGrant(grant string) {
	c.mu.Lock()
	c.grant = grant
	c.mu.Unlock()
}

func (c *Client) selectGrant(fallback string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if exp, err := config.Expiry(c.grant); err == nil && exp.After(now) {
		return c.grant
	}
	if exp, err := config.Expiry(fallback); err == nil && exp.After(now) {
		return fallback
	}
	return ""
}

func (c *Client) PrepareWithByPassServer(ctx context.Context, cfg config.Config) (Permit, error) {
	server := cfg.CFBypassForScrapingServer
	serverToken := cfg.CFBypassForScrapingServerToken
	grant := c.selectGrant(cfg.FDSP)
	if server == "" {
		return c.Prepare(ctx, grant)
	}
	if grant == "" {
		select {
		case c.prepareGate <- struct{}{}:
			defer func() { <-c.prepareGate }()
		case <-ctx.Done():
			return Permit{}, ctx.Err()
		}
		if grant = c.selectGrant(cfg.FDSP); grant != "" {
			return c.Prepare(ctx, grant)
		}

		q := map[string]string{
			"url":     greatestHits,
			"sitekey": siteKey,
		}
		var tokenOut struct {
			Token     string `json:"token"`
			UserAgent string `json:"user_agent"`
		}
		var out struct {
			SP string `json:"sp"`
		}
		err := c.json(ctx, server, http.MethodPost, "/turnstile", "/turnstile", nil, "",
			q, &tokenOut, map[string]string{"x-auth-token": serverToken})
		if err != nil || tokenOut.Token == "" {
			return Permit{}, protectedError(err)
		}

		err = c.json(ctx, mainURL, http.MethodPost, "/prepare", "/prepare", nil, "",
			map[string]any{"cf": tokenOut.Token, "renovar": true}, &out, map[string]string{"user-agent": tokenOut.UserAgent})
		if err != nil {
			return Permit{}, protectedError(err)
		}
		grant = out.SP
		c.mu.Lock()
		c.grant = grant
		c.mu.Unlock()
	}

	permit, err := c.Prepare(ctx, grant)
	if errors.Is(err, ErrCredential) {
		c.mu.Lock()
		if c.grant == grant {
			c.grant = ""
		}
		c.mu.Unlock()
	}
	return permit, err
}

const siteKey = "0x4AAAAAAD2MQMVORZcldmdE"
const greatestHits = "https://flacdownloader.com/zh/album?id=ulyc36js957to&q=queen"

func (c *Client) Media(ctx context.Context, location string, headers http.Header) (*http.Response, error) {
	return c.media(ctx, location, headers, true)
}

func (c *Client) media(ctx context.Context, location string, headers http.Header, audio bool) (*http.Response, error) {
	u, err := url.Parse(location)
	if err != nil || !validHTTPS(u) {
		return nil, errors.New("媒体地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, errors.New("媒体地址无效")
	}
	for _, header := range []string{"Range", "If-Range"} {
		if value := headers.Get(header); value != "" {
			req.Header.Set(header, value)
		}
	}
	req.Header.Set("Accept-Encoding", "identity")
	host := budgetHost(u.Hostname())
	client := c.audio
	if !audio {
		client = c.http
		if err := c.take(ctx, host); err != nil {
			return nil, err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, errors.New("媒体连接失败")
	}
	if resp.Request != nil {
		host = budgetHost(resp.Request.URL.Hostname())
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAt := c.rateLimited(host, resp.Header.Get("Retry-After"))
		_ = resp.Body.Close()
		return nil, &HTTPError{Status: resp.StatusCode, Endpoint: "media", RetryAt: retryAt}
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		c.resetBackoff(host)
	}
	return resp, nil
}
