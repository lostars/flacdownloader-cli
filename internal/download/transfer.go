package download

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

var errMedia = i18n.Error("media transfer failed", "媒体传输失败")
var errChanged = i18n.Error("media object changed", "媒体对象已变化")
var errForbidden = i18n.Error("media URL expired or access denied", "媒体地址已失效或拒绝访问")
var errContinue = i18n.Error("media server returned only a partial range", "媒体服务仅返回了部分区间")

const maxAudio = 4 << 30

type meter struct {
	total    int64
	offset   int64
	received int64
	last     time.Time
	emit     func(Event)
	timer    *time.Timer
}

func (m *meter) Write(p []byte) (int, error) {
	m.offset += int64(len(p))
	m.received += int64(len(p))
	m.timer.Reset(40 * time.Second)
	if m.offset == m.total || time.Since(m.last) >= 150*time.Millisecond {
		m.flush()
	}
	return len(p), nil
}

func (m *meter) flush() {
	if m.received > 0 {
		m.last = time.Now()
		m.emit(Event{Phase: PhaseDownload(), Bytes: m.offset, Total: m.total, Received: m.received})
		m.received = 0
	}
}

func strongETag(tag string) string {
	if len(tag) >= 2 && len(tag) <= 512 && tag[0] == '"' && tag[len(tag)-1] == '"' &&
		!strings.ContainsAny(tag[1:len(tag)-1], "\"\r\n") {
		return tag
	}
	return ""
}

func contentRange(value string) (start, end, total int64, ok bool) {
	prefix, value, found := strings.Cut(value, " ")
	if !found || prefix != "bytes" {
		return 0, 0, 0, false
	}
	span, length, found := strings.Cut(value, "/")
	a, b, foundSpan := strings.Cut(span, "-")
	start, errA := strconv.ParseInt(a, 10, 64)
	end, errB := strconv.ParseInt(b, 10, 64)
	total, errT := strconv.ParseInt(length, 10, 64)
	return start, end, total, found && foundSpan && errA == nil && errB == nil && errT == nil &&
		start >= 0 && end >= start && total > end && total <= maxAudio
}

func (m *Manager) transfer(ctx context.Context, d delivery, root *os.Root, part, statePath string, state *checkpoint, emit func(Event)) error {
	last := errMedia
	for _, location := range d.locations {
		emit(Event{Phase: PhaseWaitConn()})
		switch {
		case d.origin == "server":
			state.Transport = ""
		case site.IsProxy(location):
			state.Transport = "proxy"
		default:
			state.Transport = "direct"
		}
		failures := 0
		for segment := 0; segment < 128 && failures < 3; segment++ {
			if failures > 0 {
				delay := time.Duration(failures) * 350 * time.Millisecond
				if err := wait(ctx, delay); err != nil {
					return err
				}
			}
			err := m.transferOnce(ctx, location, d.size, root, part, statePath, state, emit)
			if err == nil {
				return nil
			}
			if ctx.Err() != nil {
				return ctx.Err()
			}
			if errors.Is(err, errContinue) {
				failures = 0
				last = errMedia
				continue
			}
			failures++
			var httpErr *site.HTTPError
			if errors.As(err, &httpErr) || (!errors.Is(err, errChanged) && !errors.Is(err, errMedia) && !errors.Is(err, errForbidden)) {
				return err
			}
			if errors.Is(err, errForbidden) {
				last = errForbidden
				break
			}
			last = errMedia
		}
	}
	return last
}

func objectIdentity(location string) string {
	key := location
	if site.IsProxy(location) {
		if u, err := url.Parse(location); err == nil {
			if raw := u.Query().Get("url"); raw != "" {
				key = "proxy:" + stripQueryAndFragment(raw)
			}
		}
	} else {
		key = stripQueryAndFragment(location)
	}
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:])
}

func stripQueryAndFragment(raw string) string {
	u, err := url.Parse(raw)
	if err != nil {
		return raw
	}
	u.RawQuery = ""
	u.Fragment = ""
	return u.String()
}

func (m *Manager) transferOnce(ctx context.Context, location string, expected int64, root *os.Root, part, statePath string, state *checkpoint, emit func(Event)) error {
	var offset int64
	info, err := root.Lstat(part)
	if err == nil {
		if !info.Mode().IsRegular() {
			return i18n.Error("staging path is occupied", "下载暂存路径已被占用")
		}
		offset = info.Size()
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	objectID := objectIdentity(location)
	requestHeaders := make(http.Header)
	if offset > 0 && state.Object == objectID && state.Total >= offset && state.Total <= maxAudio && strongETag(state.ETag) != "" {
		requestHeaders.Set("Range", fmt.Sprintf("bytes=%d-", offset))
		requestHeaders.Set("If-Range", state.ETag)
	} else {
		offset = 0
	}

	reqCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	resp, err := m.Site.Media(reqCtx, location, requestHeaders)
	if err != nil {
		if _, ok := errors.AsType[*site.HTTPError](err); ok {
			return err
		}
		return fmt.Errorf("%w: %w", errMedia, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if err := ctx.Err(); err != nil {
		return err
	}
	etag := strongETag(resp.Header.Get("ETag"))
	encoding := resp.Header.Get("Content-Encoding")
	if encoding != "" && !strings.EqualFold(encoding, "identity") {
		return i18n.Error("media response uses a non-resumable content encoding", "媒体响应使用了无法续传的内容编码")
	}

	total := resp.ContentLength
	var segmentLength int64 = -1
	switch resp.StatusCode {
	case http.StatusOK:
		offset = 0
		if total < 0 && expected > 0 {
			total = expected
		}
	case http.StatusPartialContent:
		start, end, size, ok := contentRange(resp.Header.Get("Content-Range"))
		if !ok || offset == 0 || start != offset || size != state.Total ||
			etag != state.ETag || (resp.ContentLength >= 0 && resp.ContentLength != end-start+1) {
			return resetPart(root, part, statePath, state)
		}
		total = size
		segmentLength = end - start + 1
	case http.StatusRequestedRangeNotSatisfiable:
		if offset > 0 && offset == state.Total && etag == state.ETag && (expected <= 0 || expected == offset) &&
			resp.Header.Get("Content-Range") == fmt.Sprintf("bytes */%d", offset) {
			state.Complete = true
			return writeCheckpoint(statePath, *state, false)
		}
		return resetPart(root, part, statePath, state)
	case http.StatusUnauthorized, http.StatusForbidden, http.StatusNotFound, http.StatusGone:
		return errForbidden
	default:
		return fmt.Errorf("%w (HTTP %d)", errMedia, resp.StatusCode)
	}
	if total == 0 || total > maxAudio || total < offset && total != -1 ||
		(total > 0 && expected > 0 && total != expected) {
		return i18n.Errorf("invalid media content length: %w", "媒体响应长度无效: %w", errChanged)
	}
	flags := os.O_WRONLY | os.O_CREATE | os.O_TRUNC
	if offset > 0 {
		flags = os.O_WRONLY | os.O_APPEND
	}
	file, err := root.OpenFile(part, flags, 0600)
	if err != nil {
		return err
	}
	state.ETag, state.Total, state.Complete, state.Object = etag, total, false, objectID
	if err := writeCheckpoint(statePath, *state, false); err != nil {
		_ = file.Close()
		return err
	}
	timer := time.AfterFunc(40*time.Second, cancel)
	defer timer.Stop()
	progress := &meter{total: total, offset: offset, emit: emit, timer: timer}
	limit := int64(maxAudio) - offset
	if total >= 0 {
		limit = total - offset
	}
	if segmentLength >= 0 {
		limit = segmentLength
	}
	n, copyErr := io.Copy(io.MultiWriter(file, progress), io.LimitReader(resp.Body, limit+1))
	progress.flush()
	completing := copyErr == nil && ctx.Err() == nil && n > 0 && n <= limit && (total < 0 || offset+n == total)
	var syncErr error
	if completing {
		syncErr = file.Sync()
	}
	if err := errors.Join(syncErr, file.Close()); err != nil {
		return err
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	if copyErr != nil || n == 0 || n > limit || (total >= 0 && n != limit) {
		if n > limit {
			return resetPart(root, part, statePath, state)
		}
		if copyErr != nil {
			return fmt.Errorf("%w: %w", errMedia, copyErr)
		}
		return errMedia
	}
	if total > 0 && offset+n < total {
		return errContinue
	}
	state.Complete, state.Total = true, offset+n
	return writeCheckpoint(statePath, *state, false)
}

func resetPart(root *os.Root, part, statePath string, state *checkpoint) error {
	if err := root.Remove(part); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	state.ETag, state.Total, state.Complete, state.Object = "", 0, false, ""
	if err := writeCheckpoint(statePath, *state, false); err != nil {
		return err
	}
	return errChanged
}
