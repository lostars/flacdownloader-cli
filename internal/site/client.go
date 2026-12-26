package site

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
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
	"flacdownloader/internal/i18n"
)

const (
	mainURL     = "https://flacdownloader.com"
	filesURL    = "https://dl.flacdownloader.com"
	deezerURL   = "https://api.deezer.com"
	tidalAPIURL = "https://api.tidal.com/v1"
)

var (
	ErrCredential = i18n.Error("site credential needs renewal", "站点凭证需要更新")
	ErrDelivery   = i18n.Error("site did not provide a direct asset", "站点未提供直达资源")
	ErrUncertain  = i18n.Error("queue submission status is uncertain", "队列提交结果未知")
)

type HTTPError struct {
	Status     int
	Code       string
	Reason     string
	Asked      string
	Available  string
	Endpoint   string
	Host       string
	RetryAt    time.Time
	Challenged bool
}

func (e *HTTPError) IsRegionUnavailable() bool {
	return e.Status == http.StatusNotFound && strings.EqualFold(strings.TrimSpace(e.Reason), "region")
}

func deezerQualityLabel(code string) string {
	switch strings.ToLower(strings.TrimSpace(code)) {
	case "flac":
		return "FLAC"
	case "mp3_320", "mp3":
		return "MP3 320"
	case "mp3_128":
		return "MP3 128"
	default:
		return code
	}
}

func (e *HTTPError) Error() string {
	if e.Challenged {
		return i18n.Tf("site endpoint %s hit a Cloudflare challenge (HTTP %d)", "站点接口 %s 遇到 Cloudflare 验证（HTTP %d）", e.Endpoint, e.Status)
	}
	if e.Status == http.StatusTooManyRequests {
		return i18n.Tf("site rate limited; retry after %s", "站点限流，可在 %s 后重试", e.RetryAt.Local().Format("15:04:05"))
	}
	if e.IsRegionUnavailable() {
		return i18n.T("this track is unavailable in the server region", "此曲在当前服务区域不可用")
	}
	switch e.Code {
	case "solo_aac":
		return i18n.T("this TIDAL track is AAC only", "TIDAL 此曲仅提供 AAC")
	case "flac_unavailable":
		return i18n.T("FLAC is not available for this Deezer track (try MP3 320)", "Deezer 此曲无 FLAC 音源（可改选 MP3 320）")
	case "quality_unavailable":
		if e.Asked != "" && e.Available != "" {
			return i18n.Tf("requested quality %s is unavailable on Deezer (available: %s)", "Deezer 此曲无所选音质 %s（可用：%s）",
				deezerQualityLabel(e.Asked), deezerQualityLabel(e.Available))
		}
		return i18n.T("requested quality is unavailable for this Deezer track", "Deezer 此曲不提供所选音质")
	}
	if e.Is(ErrCredential) {
		return i18n.Tf("site endpoint %s rejected credential (HTTP %d, %s)", "站点接口 %s 拒绝凭证（HTTP %d，%s）", e.Endpoint, e.Status, strings.ToLower(e.Code))
	}
	return i18n.Tf("site endpoint %s returned HTTP %d", "站点接口 %s 返回 HTTP %d", e.Endpoint, e.Status)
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
	http             *http.Client
	audio            *http.Client
	transfers        *mediaTransport
	interval         time.Duration
	now              func() time.Time
	wait             func(context.Context, time.Duration) error
	mu               sync.Mutex
	budgets          map[string]budget
	formatCache      map[string][]Format
	prepareGate      chan struct{}
	grant            string
	rejectedGrants   map[string]struct{}
	refreshFailUntil time.Time
	refreshFailErr   error
	tidalToken       string
	tidalCountry     string
	tidalExpiry      time.Time
}

func New(httpClient *http.Client, interval time.Duration) *Client {
	cfg := config.Defaults()
	return NewWithDownloadLimit(httpClient, interval, cfg.DownloadConcurrency)
}

func NewWithDownloadLimit(httpClient *http.Client, interval time.Duration, downloadLimit int) *Client {
	downloadLimit = max(1, downloadLimit)
	if httpClient == nil {
		transport := http.DefaultTransport.(*http.Transport).Clone()
		// wait for Cloudflare solver response
		transport.ResponseHeaderTimeout = 60 * time.Second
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
				initial.Header.Get("Authorization") != "" ||
				initial.URL.Hostname() == "flacdownloader.com" || initial.URL.Hostname() == "api.deezer.com" ||
				initial.URL.Hostname() == "api.tidal.com") {
			return http.ErrUseLastResponse
		}
		req.Header.Del("Referer")
		return nil
	}
	c := &Client{http: &client, interval: interval, now: time.Now, wait: sleep,
		budgets: make(map[string]budget), formatCache: make(map[string][]Format),
		prepareGate: make(chan struct{}, 1), rejectedGrants: make(map[string]struct{})}
	audio := client
	base := client.Transport
	if base == nil {
		base = http.DefaultTransport
	}
	c.transfers = &mediaTransport{
		base:         base,
		waitCooldown: c.waitCooldown,
		isCooled:     c.isCooled,
		slots:        mediaSlots{limit: downloadLimit},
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

func (c *Client) waitCooldown(ctx context.Context, host string) error {
	for {
		if err := ctx.Err(); err != nil {
			return err
		}
		c.mu.Lock()
		delay := c.budgets[host].until.Sub(c.now())
		c.mu.Unlock()
		if delay <= 0 {
			return nil
		}
		if err := c.wait(ctx, delay); err != nil {
			return err
		}
	}
}

func (c *Client) isCooled(host string) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.budgets[host].until.After(c.now())
}

func (c *Client) tryTake(ctx context.Context, host string) (bool, error) {
	if err := ctx.Err(); err != nil {
		return false, err
	}
	c.mu.Lock()
	b := c.budgets[host]
	now := c.now()
	if b.until.After(now) {
		c.mu.Unlock()
		return false, nil
	}
	var delay time.Duration
	if c.interval > 0 {
		slot := maxTime(b.next, now)
		b.next = slot.Add(c.interval)
		c.budgets[host] = b
		delay = slot.Sub(now)
	}
	c.mu.Unlock()
	if delay > 0 {
		if err := c.wait(ctx, delay); err != nil {
			return false, err
		}
	}
	if c.isCooled(host) {
		return false, nil
	}
	return true, nil
}

func (c *Client) take(ctx context.Context, host string) error {
	for {
		if err := c.waitCooldown(ctx, host); err != nil {
			return err
		}
		ok, err := c.tryTake(ctx, host)
		if err != nil {
			return err
		}
		if ok {
			return nil
		}
	}
}

func maxTime(a, b time.Time) time.Time {
	if b.After(a) {
		return b
	}
	return a
}

func minTime(a, b time.Time) time.Time {
	if b.Before(a) {
		return b
	}
	return a
}

const maxRateLimitCooldown = 30 * time.Minute

func (c *Client) rateLimited(host, value string) time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	b := c.budgets[host]
	now := c.now()
	capAt := now.Add(maxRateLimitCooldown)
	var until time.Time
	if seconds, err := strconv.ParseInt(strings.TrimSpace(value), 10, 32); err == nil && seconds >= 0 {
		until = minTime(now.Add(time.Duration(seconds)*time.Second), capAt)
	} else if date, err := http.ParseTime(value); err == nil {
		until = minTime(maxTime(date, now), capAt)
	} else {
		b.backoff = min(max(2*time.Minute, 2*b.backoff), maxRateLimitCooldown)
		until = now.Add(b.backoff)
	}
	b.until = minTime(maxTime(b.until, until), capAt)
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

const (
	defaultJSONTimeout  = 25 * time.Second
	bypassJSONTimeout   = 60 * time.Second
	refreshFailCooldown = 3 * time.Second
)

type unsentError struct{ err error }

func (e unsentError) Error() string { return e.err.Error() }
func (e unsentError) Unwrap() error { return e.err }

func (c *Client) json(ctx context.Context, base, method, endpoint, route string, q url.Values, token string, input, output any, headers ...map[string]string) error {
	return c.jsonWithTimeout(ctx, defaultJSONTimeout, base, method, endpoint, route, q, token, input, output, headers...)
}

func (c *Client) jsonWithTimeout(ctx context.Context, timeout time.Duration, base, method, endpoint, route string, q url.Values, token string, input, output any, headers ...map[string]string) error {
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
		retry, err := c.jsonOnce(ctx, timeout, base, method, endpoint, route, q, token, data, output, headers...)
		if !retry || attempt+1 == attempts {
			return err
		}
	}
	return nil
}

func (c *Client) jsonOnce(ctx context.Context, timeout time.Duration, base, method, endpoint, route string, q url.Values, token string, data []byte, output any, headers ...map[string]string) (bool, error) {
	requestURL := base + route
	if len(q) > 0 {
		requestURL += "?" + q.Encode()
	}
	req, err := http.NewRequestWithContext(ctx, method, requestURL, bytes.NewReader(data))
	if err != nil {
		return false, unsentError{i18n.Errorf("failed to build site request %s: %w", "无法构造站点请求 %s: %w", endpoint, err)}
	}
	rawHost := req.URL.Hostname()
	host := budgetHost(rawHost)
	if IsSiteHost(rawHost) {
		if err := c.take(ctx, host); err != nil {
			return false, unsentError{err}
		}
	} else if err := c.waitCooldown(ctx, host); err != nil {
		return false, unsentError{err}
	}
	if err := ctx.Err(); err != nil {
		return false, unsentError{err}
	}
	requestCtx, cancel := context.WithTimeout(ctx, timeout)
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
		return true, i18n.Errorf("failed to connect to site endpoint %s: %w", "连接站点接口 %s 失败: %w", endpoint, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.Header.Get("Cf-Mitigated") == "challenge" {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		return false, &HTTPError{Status: resp.StatusCode, Endpoint: endpoint, Host: host, Challenged: true}
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		return false, &HTTPError{Status: resp.StatusCode, Endpoint: endpoint, Host: host, RetryAt: c.rateLimited(host, resp.Header.Get("Retry-After"))}
	}
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		var body struct {
			Error     string
			Motivo    string
			Asked     string
			Available string
		}
		raw, _ := io.ReadAll(io.LimitReader(resp.Body, 16384))
		_ = json.Unmarshal(raw, &body)
		return resp.StatusCode >= 500, &HTTPError{
			Status:    resp.StatusCode,
			Code:      body.Error,
			Reason:    body.Motivo,
			Asked:     body.Asked,
			Available: body.Available,
			Endpoint:  endpoint,
			Host:      host,
		}
	}
	c.resetBackoff(host)
	if output == nil {
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		return false, nil
	}
	const maxJSONBody = 8 << 20
	raw, err := io.ReadAll(io.LimitReader(resp.Body, maxJSONBody+1))
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		return method == http.MethodGet, i18n.Errorf("failed to read response from site endpoint %s: %w", "读取站点接口 %s 响应失败: %w", endpoint, err)
	}
	if len(raw) > maxJSONBody {
		return false, i18n.Errorf("site endpoint %s returned an oversized response", "站点接口 %s 返回响应过大", endpoint)
	}
	var body json.RawMessage
	if err := json.Unmarshal(raw, &body); err != nil {
		return false, i18n.Errorf("site endpoint %s returned invalid data: %w", "站点接口 %s 返回无效数据: %w", endpoint, err)
	}
	var status struct{ Error string }
	_ = json.Unmarshal(body, &status)
	if status.Error != "" && !strings.Contains(endpoint, "/jobs/") && endpoint != "/status/{id}" {
		return false, &HTTPError{Status: resp.StatusCode, Code: status.Error, Endpoint: endpoint}
	}
	if err := json.Unmarshal(body, output); err != nil {
		return false, i18n.Errorf("site endpoint %s returned an unrecognized payload: %w", "站点接口 %s 返回未识别的数据结构: %w", endpoint, err)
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
		return Permit{}, prepareError(err)
	}
	if out.Token == "" {
		return Permit{}, i18n.Error("site did not return a download token", "站点未返回下载令牌")
	}
	out.Grant = grant
	return out, nil
}

func prepareError(err error) error {
	err = protectedError(err)
	if errors.Is(err, ErrCredential) {
		return err
	}
	var h *HTTPError
	if errors.As(err, &h) && h.Status == http.StatusForbidden && !h.Challenged && h.Code != "" {
		return i18n.Errorf("%w (%w)", "%w（%w）", ErrCredential, err)
	}
	return err
}

func (c *Client) SetInterval(interval time.Duration) {
	c.mu.Lock()
	c.interval = max(0, interval)
	c.mu.Unlock()
}

func (c *Client) SetGrant(grant string) {
	trimmed := strings.TrimSpace(grant)
	c.mu.Lock()
	c.grant = grant
	delete(c.rejectedGrants, trimmed)
	c.refreshFailUntil = time.Time{}
	c.refreshFailErr = nil
	c.mu.Unlock()
}

func (c *Client) invalidateGrant(grant string) {
	trimmed := strings.TrimSpace(grant)
	if trimmed == "" {
		return
	}
	c.mu.Lock()
	if strings.TrimSpace(c.grant) == trimmed {
		c.grant = ""
	}
	if c.rejectedGrants == nil {
		c.rejectedGrants = make(map[string]struct{})
	}
	now := c.now()
	for old := range c.rejectedGrants {
		if exp, err := config.Expiry(old); err != nil || !exp.After(now) {
			delete(c.rejectedGrants, old)
		}
	}
	if len(c.rejectedGrants) >= 64 {
		clear(c.rejectedGrants)
	}
	c.rejectedGrants[trimmed] = struct{}{}
	c.mu.Unlock()
}

func (c *Client) selectGrant(fallback string) string {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.now()
	if trimmed := strings.TrimSpace(c.grant); trimmed != "" {
		if _, rejected := c.rejectedGrants[trimmed]; !rejected {
			if exp, err := config.Expiry(c.grant); err == nil && exp.After(now) {
				return c.grant
			}
		}
	}
	if trimmed := strings.TrimSpace(fallback); trimmed != "" {
		if _, rejected := c.rejectedGrants[trimmed]; !rejected {
			if exp, err := config.Expiry(fallback); err == nil && exp.After(now) {
				return fallback
			}
		}
	}
	return ""
}

func (c *Client) refreshGrant(ctx context.Context, cfg config.Config) (string, error) {
	select {
	case c.prepareGate <- struct{}{}:
		defer func() { <-c.prepareGate }()
	case <-ctx.Done():
		return "", ctx.Err()
	}
	if grant := c.selectGrant(cfg.FDSP); grant != "" {
		return grant, nil
	}
	c.mu.Lock()
	if c.refreshFailErr != nil && c.now().Before(c.refreshFailUntil) {
		cachedErr := c.refreshFailErr
		c.mu.Unlock()
		return "", cachedErr
	}
	c.mu.Unlock()

	recordFail := func(err error) (string, error) {
		if ctx.Err() == nil && err != nil {
			c.mu.Lock()
			c.refreshFailUntil = c.now().Add(refreshFailCooldown)
			c.refreshFailErr = err
			c.mu.Unlock()
		}
		return "", err
	}

	q := map[string]string{
		"url":     credentialAlbumURL,
		"sitekey": siteKey,
	}
	var tokenOut struct {
		Token     string `json:"token"`
		UserAgent string `json:"user_agent"`
	}
	var out struct {
		SP string `json:"sp"`
	}
	server := strings.TrimRight(strings.TrimSpace(cfg.CFBypassForScrapingServer), "/")
	var bypassHeaders map[string]string
	if tok := strings.TrimSpace(cfg.CFBypassForScrapingServerToken); tok != "" {
		bypassHeaders = map[string]string{"x-auth-token": tok}
	}
	err := c.jsonWithTimeout(ctx, bypassJSONTimeout, server, http.MethodPost, "/turnstile", "/turnstile", nil, "",
		q, &tokenOut, bypassHeaders)
	if err != nil {
		var h *HTTPError
		if errors.As(err, &h) && h.Status == http.StatusUnauthorized {
			return recordFail(i18n.Error("bypass server authentication failed (HTTP 401); check token", "bypass 服务鉴权失败（HTTP 401），请检查 token"))
		}
		return recordFail(err)
	}
	if tokenOut.Token == "" {
		return recordFail(i18n.Error("CF Bypass server did not return a valid token", "CF Bypass 服务未返回有效 token"))
	}

	var prepareHeaders map[string]string
	if ua := strings.TrimSpace(tokenOut.UserAgent); ua != "" {
		prepareHeaders = map[string]string{"user-agent": ua}
	}
	err = c.json(ctx, mainURL, http.MethodPost, "/prepare", "/prepare", nil, "",
		map[string]any{"cf": tokenOut.Token, "renovar": true}, &out, prepareHeaders)
	if err != nil {
		return recordFail(protectedError(err))
	}
	if out.SP == "" {
		return recordFail(i18n.Error("site did not return a new credential", "站点未返回新的凭证"))
	}
	trimmedSP := strings.TrimSpace(out.SP)
	c.mu.Lock()
	c.grant = out.SP
	delete(c.rejectedGrants, trimmedSP)
	c.refreshFailUntil = time.Time{}
	c.refreshFailErr = nil
	c.mu.Unlock()
	return out.SP, nil
}

func (c *Client) CheckBypass(ctx context.Context, server, token string) error {
	base := strings.TrimRight(strings.TrimSpace(server), "/")
	u, err := url.Parse(base)
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
		return i18n.Error("invalid bypass server URL", "bypass 服务地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, base+"/health", nil)
	if err != nil {
		return i18n.Error("invalid bypass server URL", "bypass 服务地址无效")
	}
	req.Header.Set("Accept", "application/json")
	if strings.TrimSpace(token) != "" {
		req.Header.Set("x-auth-token", token)
	}
	probeClient := *c.http
	probeClient.CheckRedirect = func(*http.Request, []*http.Request) error {
		return http.ErrUseLastResponse
	}
	resp, err := probeClient.Do(req)
	if err != nil {
		if errors.Is(ctx.Err(), context.DeadlineExceeded) {
			return i18n.Error("bypass server connection timed out", "连接 bypass 服务超时")
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return i18n.Errorf("bypass server unreachable: %w", "bypass 服务不可达: %w", err)
	}
	_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 4096))
	_ = resp.Body.Close()
	if resp.StatusCode == http.StatusUnauthorized {
		return i18n.Error("bypass server authentication failed (HTTP 401); check token", "bypass 服务鉴权失败（HTTP 401），请检查 token")
	}
	if resp.StatusCode >= 500 {
		return i18n.Errorf("bypass server unavailable (HTTP %d)", "bypass 服务不可用（HTTP %d）", resp.StatusCode)
	}
	return nil
}

func (c *Client) PrepareWithByPassServer(ctx context.Context, cfg config.Config) (Permit, error) {
	server := strings.TrimSpace(cfg.CFBypassForScrapingServer)
	grant := c.selectGrant(cfg.FDSP)
	if server == "" {
		return c.Prepare(ctx, grant)
	}
	refreshed := false
	if grant == "" {
		var err error
		grant, err = c.refreshGrant(ctx, cfg)
		if err != nil {
			return Permit{}, err
		}
		refreshed = true
	}

	permit, err := c.Prepare(ctx, grant)
	if err == nil {
		if permit.Remaining != nil && *permit.Remaining <= 0 {
			c.invalidateGrant(grant)
		}
		return permit, nil
	}
	if errors.Is(err, ErrCredential) {
		c.invalidateGrant(grant)
		if !refreshed {
			var refreshErr error
			grant, refreshErr = c.refreshGrant(ctx, cfg)
			if refreshErr != nil {
				return Permit{}, refreshErr
			}
			permit, err = c.Prepare(ctx, grant)
			if err == nil && permit.Remaining != nil && *permit.Remaining <= 0 {
				c.invalidateGrant(grant)
			} else if errors.Is(err, ErrCredential) {
				c.invalidateGrant(grant)
			}
		}
	}
	return permit, err
}

const (
	siteKey            = "0x4AAAAAAD2MQMVORZcldmdE"
	credentialAlbumURL = "https://flacdownloader.com/zh/album?id=u91p0gl08esda"
)

func (c *Client) Media(ctx context.Context, location string, headers http.Header) (*http.Response, error) {
	return c.media(ctx, location, headers, true)
}

func (c *Client) media(ctx context.Context, location string, headers http.Header, audio bool) (*http.Response, error) {
	u, err := url.Parse(location)
	if err != nil || !validHTTPS(u) {
		return nil, i18n.Error("invalid media URL", "媒体地址无效")
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, location, nil)
	if err != nil {
		return nil, i18n.Error("invalid media URL", "媒体地址无效")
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
		if err := c.waitCooldown(ctx, host); err != nil {
			return nil, err
		}
	}
	resp, err := client.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, i18n.Errorf("media connection failed: %w", "媒体连接失败: %w", err)
	}
	if resp.Request != nil {
		host = budgetHost(resp.Request.URL.Hostname())
	}
	if resp.StatusCode == http.StatusTooManyRequests {
		retryAt := c.rateLimited(host, resp.Header.Get("Retry-After"))
		_, _ = io.Copy(io.Discard, io.LimitReader(resp.Body, 16384))
		_ = resp.Body.Close()
		return nil, &HTTPError{Status: resp.StatusCode, Endpoint: "media", Host: host, RetryAt: retryAt}
	}
	if resp.StatusCode == http.StatusOK || resp.StatusCode == http.StatusPartialContent {
		c.resetBackoff(host)
	}
	return resp, nil
}
