package download

import (
	"context"
	"crypto/rand"
	"encoding/json"
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"time"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
	"flacdownloader/internal/metadata"
	"flacdownloader/internal/replace"
	"flacdownloader/internal/site"
)

func PhaseDownload() string { return i18n.T("Downloading", "下载") }
func PhaseWaitConn() string { return i18n.T("Waiting for connection", "等待下载连接") }
func PhaseTagging() string  { return i18n.T("Writing metadata", "写入元数据") }
func PhasePermit() string   { return i18n.T("Requesting download token", "申请下载令牌") }
func PhaseResolve() string  { return i18n.T("Resolving download URL", "解析下载地址") }
func PhaseQueue() string    { return i18n.T("Waiting in site queue", "等待站点队列") }

type Task struct {
	Track  site.Track
	Format site.Format
	Album  *site.Album
}

type Event struct {
	Phase        string
	Bytes, Total int64
	Received     int64
	Remaining    *int
	Grant        string
}

type Result struct {
	Path    string
	Skipped bool
	Warning string
}

type Manager struct {
	Site      *site.Client
	StateDir  string
	OutputDir string
	Cfg       config.Config
	Covers    *CoverCache
}

type checkpoint struct {
	Job          site.ID        `json:"job,omitempty"`
	QueuePending bool           `json:"queue_pending,omitempty"`
	ETag         string         `json:"etag,omitempty"`
	Object       string         `json:"object,omitempty"`
	Total        int64          `json:"total,omitempty"`
	Complete     bool           `json:"complete,omitempty"`
	Name         string         `json:"name,omitempty"`
	Quality      string         `json:"quality,omitempty"`
	Origin       string         `json:"origin,omitempty"`
	Transport    string         `json:"transport,omitempty"`
	Key          string         `json:"key,omitempty"`
	OutputDir    string         `json:"output_dir,omitempty"`
	PartRel      string         `json:"part_rel,omitempty"`
	Tags         *site.Metadata `json:"tags,omitempty"`
}

type delivery struct {
	locations             []string
	name, quality, origin string
	size                  int64
	tags                  site.Metadata
	key                   string
}

type observer interface {
	Progress(Event)
	Overwrite(context.Context, string) (bool, error)
}

func (m *Manager) Download(ctx context.Context, task Task, observer observer) (Result, error) {
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if task.Track.ID == "" || task.Format.Extension() == "" {
		return Result{}, i18n.Error("download task is missing track or format", "下载任务缺少曲目或音质")
	}
	expanded, err := config.ExpandPath(m.OutputDir)
	if err != nil {
		return Result{}, err
	}
	output, err := filepath.Abs(expanded)
	if err != nil {
		return Result{}, err
	}
	if err := os.MkdirAll(output, 0755); err != nil {
		return Result{}, err
	}
	output, err = filepath.EvalSymlinks(output)
	if err != nil {
		return Result{}, err
	}
	root, err := os.OpenRoot(output)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = root.Close() }()
	dir := "."
	if task.Album != nil {
		dir = filepath.Dir(targetNameWithTemplates(task, "", task.Format.Extension(), m.Cfg.TrackTemplate, m.Cfg.AlbumTemplate))
		if dir != "." {
			if err := root.MkdirAll(dir, 0755); err != nil {
				return Result{}, err
			}
		}
	}
	stateDir := filepath.Join(m.StateDir, "downloads")
	if err := os.MkdirAll(stateDir, 0700); err != nil {
		return Result{}, err
	}
	key := taskKeyHash(output, dir, task)
	statePath := filepath.Join(stateDir, key+".json")
	part := filepath.Join(dir, ".flacdownloader-"+key+".part")
	lockfile, err := acquireTaskLock(filepath.Join(stateDir, key+".lock"))
	if err != nil {
		if isLockContention(err) {
			return Result{}, i18n.Error("this download task is already running in another process", "这个下载任务正在另一个进程中处理")
		}
		return Result{}, err
	}
	defer func() { _ = lockfile.Close() }()
	state, err := readCheckpointOrReset(root, part, statePath)
	if err != nil {
		return Result{}, err
	}
	if state.QueuePending && state.Job == "" {
		return Result{}, i18n.Errorf("%w. After confirming the site did not accept it, remove %s and retry", "%w。确认站点未接收后，可手动移除恢复记录 %s 再提交", site.ErrUncertain, statePath)
	}
	state.OutputDir = output
	state.PartRel = part

	var target string
	var prior os.FileInfo
	ensureTarget := func(name string, ext string) error {
		candidate := targetNameWithTemplates(task, name, ext, m.Cfg.TrackTemplate, m.Cfg.AlbumTemplate)
		if target == candidate {
			return nil
		}
		var err error
		prior, err = confirm(ctx, observer, root, output, candidate)
		if err == nil || errors.Is(err, errSkip) {
			target = candidate
		}
		return err
	}
	if task.Album != nil || (strings.TrimSpace(m.Cfg.TrackTemplate) != "" && strings.TrimSpace(task.Track.Title) != "") {
		// The actual format may differ and will be checked again after download.
		if err := ensureTarget("", task.Format.Extension()); err != nil {
			return skipped(output, target, err)
		}
	}
	complete := false
	if state.Complete && state.Name != "" && state.Total > 0 && state.Total <= maxAudio {
		if info, err := root.Lstat(part); err == nil && info.Mode().IsRegular() && info.Size() == state.Total {
			complete = true
		}
	}
	d := delivery{name: state.Name, quality: state.Quality, size: state.Total, origin: state.Origin, key: state.Key}
	if state.Tags != nil {
		d.tags = *state.Tags
	}
	if state.Job != "" {
		d.origin = "server"
		d.key = ""
	}
	var decPath string
	defer func() {
		if decPath != "" {
			_ = root.Remove(decPath)
		}
	}()
	prepareDecrypted := func(keyHex string) error {
		if decPath != "" {
			_ = root.Remove(decPath)
			decPath = ""
		}
		candidate := filepath.Join(dir, ".flacdownloader-"+rand.Text()+".tmp")
		if err := decryptDeezerPart(ctx, root, part, candidate, keyHex); err != nil {
			return err
		}
		f, err := root.Open(candidate)
		if err != nil {
			_ = root.Remove(candidate)
			return err
		}
		_, detectErr := metadata.Detect(f)
		_ = f.Close()
		if detectErr != nil {
			_ = root.Remove(candidate)
			return detectErr
		}
		decPath = candidate
		return nil
	}
	if !complete {
		get := func(media delivery) (delivery, error) {
			d = media
			if err := ensureTarget(d.name, mediaExtension(d.name, task.Format)); err != nil {
				return d, err
			}
			state.Name, state.Quality, state.Origin, state.Key = d.name, d.quality, d.origin, d.key
			resumableTags := d.tags
			resumableTags.Cover = ""
			state.Tags = &resumableTags
			if err := m.transfer(ctx, d, root, part, statePath, &state, observer.Progress); err != nil {
				return d, err
			}
			if d.key != "" {
				if err := prepareDecrypted(d.key); err != nil {
					if ctx.Err() != nil {
						return d, ctx.Err()
					}
					_ = resetPart(root, part, statePath, &state)
					return d, errMedia
				}
			}
			return d, nil
		}
		if state.Job == "" {
			var directErr error
			for attempt := range 2 {
				media, err := m.direct(ctx, task, observer)
				if err == nil {
					d, err = get(media)
				}
				directErr = err
				if err == nil || (attempt == 0 && !errors.Is(err, errForbidden)) {
					break
				}
			}
			if directErr == nil {
				complete = true
			} else if !tryQueue(ctx, directErr) {
				return skipped(output, target, directErr)
			}
		}
		if !complete {
			if decPath != "" {
				_ = root.Remove(decPath)
				decPath = ""
			}
			media, err := m.queue(ctx, task, statePath, &state, observer)
			if err != nil {
				return Result{}, err
			}
			d, err = get(media)
			if err != nil {
				if task.Track.Source == site.Deezer && state.Job != "" && !errors.Is(err, errSkip) && ctx.Err() == nil {
					ackCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
					_ = m.Site.Done(ackCtx, site.Deezer, state.Job, site.Receipt{OK: false})
					cancel()
				}
				return skipped(output, target, err)
			}
		}
	}

	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	if d.key != "" && decPath == "" {
		if err := prepareDecrypted(d.key); err != nil {
			if ctx.Err() == nil {
				_ = resetPart(root, part, statePath, &state)
			}
			return Result{}, err
		}
	}
	sourcePath := part
	if decPath != "" {
		sourcePath = decPath
	}
	raw, err := root.OpenFile(sourcePath, os.O_RDWR, 0600)
	if err != nil {
		return Result{}, err
	}
	defer func() { _ = raw.Close() }()
	ext, err := metadata.Detect(raw)
	if err != nil {
		_ = raw.Close()
		_ = resetPart(root, part, statePath, &state)
		return Result{}, err
	}
	if err := ensureTarget(d.name, ext); err != nil {
		if errors.Is(err, errSkip) {
			_ = raw.Close()
			_ = root.Remove(part)
			_ = os.Remove(statePath)
		}
		return skipped(output, target, err)
	}

	var warnings []string
	if ext != task.Format.Extension() {
		warnings = append(warnings, i18n.Tf("actual format is %s (selected %s)", "实际格式为 %s（所选 %s）", strings.ToUpper(strings.TrimPrefix(ext, ".")), task.Format.Label))
	}
	observer.Progress(Event{Phase: PhaseTagging()})
	tags := d.tags.WithTrack(task.Track)
	var cover metadata.Cover
	coverURL := tags.Cover
	if coverURL == "" && task.Album != nil {
		coverURL = strings.TrimSpace(task.Album.Cover)
	}
	if coverURL != "" {
		var coverErr error
		cover, coverErr = m.fetchEmbedCover(ctx, coverURL)
		if coverErr != nil {
			warnings = append(warnings, i18n.T("cover fetch or validation failed", "封面获取或校验失败"))
		}
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}

	stage := sourcePath
	inPlace := false
	if ext == ".flac" {
		ok, modified, tagErr := metadata.TryWriteFLACInPlace(ctx, raw, tags, cover)
		if tagErr != nil {
			if modified {
				_ = raw.Close()
				_ = resetPart(root, part, statePath, &state)
				return Result{}, tagErr
			}
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			var fileErr *os.PathError
			if errors.As(tagErr, &fileErr) {
				return Result{}, tagErr
			}
			warnings = append(warnings, i18n.T("metadata write failed; kept original audio", "标签写入失败，保留原始音频"))
			if err := errors.Join(raw.Sync(), raw.Close()); err != nil {
				return Result{}, err
			}
			inPlace = true
		} else if ok {
			if err := errors.Join(raw.Sync(), raw.Close()); err != nil {
				return Result{}, err
			}
			inPlace = true
		}
	}
	if !inPlace {
		tmpPath := filepath.Join(dir, ".flacdownloader-"+rand.Text()+".tmp")
		tagged, err := root.OpenFile(tmpPath, os.O_EXCL|os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return Result{}, err
		}
		defer func() {
			_ = root.Remove(tmpPath)
		}()
		tagErr := metadata.Write(ctx, raw, tagged, ext, tags, cover)
		if tagErr != nil {
			_ = tagged.Close()
			if ctx.Err() != nil {
				return Result{}, ctx.Err()
			}
			var fileErr *os.PathError
			if errors.As(tagErr, &fileErr) {
				return Result{}, tagErr
			}
			warnings = append(warnings, i18n.T("metadata write failed; kept original audio", "标签写入失败，保留原始音频"))
			if err := errors.Join(raw.Sync(), raw.Close()); err != nil {
				return Result{}, err
			}
			stage = sourcePath
		} else {
			_ = raw.Close()
			if err := errors.Join(tagged.Sync(), tagged.Close()); err != nil {
				return Result{}, err
			}
			stage = tmpPath
		}
	}
	if err := publish(ctx, observer, root, output, stage, target, prior); err != nil {
		if errors.Is(err, errSkip) {
			_ = root.Remove(part)
			_ = os.Remove(statePath)
		}
		return skipped(output, target, err)
	}
	if task.Album != nil && len(cover.Data) > 0 {
		if err := saveAlbumCover(root, dir, cover); err != nil {
			warnings = append(warnings, i18n.T("failed to save album cover file", "保存专辑封面文件失败"))
		}
	}

	_ = root.Remove(part)
	_ = os.Remove(statePath)
	pruneStaleLocks(stateDir, key+".lock")
	receiptURL := task.Track.URL
	if task.Track.Source == site.Deezer && state.Job == "" && d.tags.SourceID != "" {
		receiptURL = "https://www.deezer.com/track/" + url.PathEscape(string(d.tags.SourceID))
	}
	receiptTitle := task.Track.Title
	if d.tags.Title != "" {
		receiptTitle = d.tags.Title
	}
	receiptArtist := task.Track.Artist
	if d.tags.Artist != "" {
		receiptArtist = d.tags.Artist
	}
	receipt := site.Receipt{OK: true, URL: receiptURL, Title: receiptTitle, Artist: receiptArtist,
		Quality: d.quality, Filename: d.name, Size: state.Total, Origin: d.origin}
	if task.Track.Source == site.Qobuz {
		receipt.Transport = state.Transport
	}
	if task.Album != nil {
		receipt.From = "album"
	}
	if task.Track.Source != site.Qobuz || state.Job == "" {
		ackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), 3*time.Second)
		_ = m.Site.Done(ackCtx, task.Track.Source, state.Job, receipt)
		cancel()
	}
	return Result{Path: filepath.Join(output, target), Warning: strings.Join(warnings, i18n.T("; ", "；"))}, nil
}

func tryQueue(ctx context.Context, err error) bool {
	if ctx.Err() != nil || errors.Is(err, site.ErrCredential) {
		return false
	}
	var failed *site.HTTPError
	if errors.As(err, &failed) {
		return !failed.Challenged && failed.Status != 429 &&
			!failed.IsRegionUnavailable() &&
			failed.Code != "solo_aac" &&
			failed.Code != "flac_unavailable" &&
			failed.Code != "quality_unavailable"
	}
	return errors.Is(err, errMedia) || errors.Is(err, errForbidden) || errors.Is(err, site.ErrDelivery)
}

func (m *Manager) permit(ctx context.Context, observer observer) (site.Permit, error) {
	observer.Progress(Event{Phase: PhasePermit()})
	permit, err := m.Site.PrepareWithByPassServer(ctx, m.Cfg)
	if err == nil {
		observer.Progress(Event{Phase: PhaseResolve(), Remaining: permit.Remaining, Grant: permit.Grant})
	}
	return permit, err
}

func (m *Manager) direct(ctx context.Context, task Task, observer observer) (delivery, error) {
	permit, err := m.permit(ctx, observer)
	if err != nil {
		return delivery{}, err
	}
	asset, err := m.Site.Asset(ctx, permit, task.Track, task.Format, task.Album != nil)
	if err != nil {
		return delivery{}, err
	}
	locations := []string{site.Proxy(asset.URL)}
	if task.Track.Source == site.Qobuz {
		locations = append([]string{asset.URL}, locations...)
	}
	origin := asset.Origin
	if task.Track.Source == site.Tidal && origin == "" {
		origin = "direct"
	}
	return delivery{
		locations: locations,
		name:      asset.Name,
		quality:   string(asset.Quality),
		origin:    origin,
		size:      asset.Size,
		tags:      asset.Metadata,
		key:       asset.Key,
	}, nil
}

func (m *Manager) queue(ctx context.Context, task Task, statePath string, state *checkpoint, observer observer) (delivery, error) {
	if state.Job == "" {
		permit, err := m.permit(ctx, observer)
		if err != nil {
			return delivery{}, err
		}
		state.QueuePending = true
		if err := writeCheckpoint(statePath, *state, true); err != nil {
			return delivery{}, err
		}
		id, err := m.Site.Queue(ctx, permit, task.Track, task.Format)
		if err != nil {
			if !errors.Is(err, site.ErrUncertain) {
				state.QueuePending = false
				if saveErr := writeCheckpoint(statePath, *state, true); saveErr != nil {
					return delivery{}, saveErr
				}
			}
			return delivery{}, err
		}
		state.QueuePending, state.Job = false, id
		if err := writeCheckpoint(statePath, *state, true); err != nil {
			return delivery{}, i18n.Errorf("job %s submitted, but saving recovery state failed: %w", "任务 %s 已提交，恢复状态保存失败: %w", id, err)
		}
	}
	observer.Progress(Event{Phase: PhaseQueue()})
	pollCtx, cancel := context.WithTimeout(ctx, 15*time.Minute)
	defer cancel()
	var mirrorQuality string
	for attempt := 0; ; attempt++ {
		if attempt > 0 {
			delay := 2*time.Second + time.Duration(attempt/12)*time.Second
			if err := wait(pollCtx, min(delay, 8*time.Second)); err != nil {
				return delivery{}, err
			}
		}
		job, err := m.Site.Job(pollCtx, task.Track.Source, state.Job)
		if err != nil {
			return delivery{}, err
		}
		switch job.Status {
		case "done", "completed":
			location, err := site.JobLocation(task.Track.Source, job)
			if err != nil {
				return delivery{}, err
			}
			quality := string(job.Quality)
			if quality == "" {
				quality = mirrorQuality
			}
			return delivery{
				locations: []string{location},
				name:      job.Name(),
				quality:   quality,
				origin:    "server",
				size:      job.Size,
				tags:      job.Metadata,
			}, nil
		case "error", "failed", "cancelled", "expired":
			if task.Track.Source == site.Tidal {
				ackCtx, cancel := context.WithTimeout(ctx, 3*time.Second)
				errCode := strings.TrimSpace(job.Error)
				if errCode == "" {
					errCode = "queue_failed"
				}
				_ = m.Site.Done(ackCtx, task.Track.Source, state.Job, site.Receipt{
					URL: task.Track.URL, Title: task.Track.Title, Artist: task.Track.Artist,
					Quality: string(task.Format.ID), Origin: "server", Error: errCode,
				})
				cancel()
			}
			state.Job = ""
			if err := writeCheckpoint(statePath, *state, false); err != nil {
				return delivery{}, err
			}
			if isRegionUnavailableJob(job) {
				return delivery{}, i18n.Error("this track is unavailable in the server region", "此曲在当前服务区域不可用")
			}
			if detail := queueJobFailureDetail(job); detail != "" {
				return delivery{}, i18n.Errorf("site queue job failed (%s)", "站点队列任务失败（%s）", detail)
			}
			return delivery{}, i18n.Error("site queue job failed", "站点队列任务失败")
		case "mirror":
			if job.Mirror != nil {
				mirrorQuality = string(job.Mirror.Quality)
				observer.Progress(Event{Phase: i18n.Tf("Site mirror %d/%d · %s", "站点镜像 %d/%d · %s", job.Mirror.Attempt, job.Mirror.Total, mirrorQuality)})
			}
		default:
			if progress := string(job.Progress); progress != "" {
				observer.Progress(Event{Phase: i18n.Tf("Site queue %s%%", "站点队列进度 %s%%", progress)})
			}
		}
	}
}

func isRegionUnavailableJob(job site.Job) bool {
	if job.ErrorType == "structural" || strings.EqualFold(strings.TrimSpace(job.Error), "no_disponible") {
		return true
	}
	text := strings.ToLower(strings.TrimSpace(job.Error + " " + job.Message))
	if text == "" {
		return false
	}
	return strings.Contains(text, "no está en el catálogo") ||
		strings.Contains(text, "no esta en el catalogo") ||
		strings.Contains(text, "no disponible en") ||
		strings.Contains(text, "not available in") ||
		strings.Contains(text, "not in the catalog")
}

func queueJobFailureDetail(job site.Job) string {
	clean := func(s string) string {
		s = strings.Join(strings.Fields(s), " ")
		if runes := []rune(s); len(runes) > 160 {
			return string(runes[:160]) + "…"
		}
		return s
	}
	var parts []string
	if status := clean(job.Status); status != "" && status != "error" && status != "failed" {
		parts = append(parts, status)
	}
	if errType := clean(job.ErrorType); errType != "" {
		parts = append(parts, errType)
	}
	errMsg := clean(job.Error)
	if errMsg != "" {
		parts = append(parts, errMsg)
	}
	if msg := clean(job.Message); msg != "" && msg != errMsg {
		parts = append(parts, msg)
	}
	if len(parts) == 0 {
		if status := clean(job.Status); status != "" {
			parts = append(parts, status)
		}
	}
	return strings.Join(parts, ": ")
}

func wait(ctx context.Context, duration time.Duration) error {
	timer := time.NewTimer(duration)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-timer.C:
		return nil
	}
}

const maxCheckpointBytes = 128 << 10

func readCheckpoint(path string) (checkpoint, error) {
	var state checkpoint
	f, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	raw, readErr := io.ReadAll(io.LimitReader(f, maxCheckpointBytes+1))
	_ = f.Close()
	if readErr != nil {
		return state, readErr
	}
	if len(raw) > maxCheckpointBytes {
		return state, i18n.Errorf("failed to read download recovery checkpoint %s: file too large", "下载恢复记录 %s 无法读取：文件过大", path)
	}
	if err := json.Unmarshal(raw, &state); err != nil {
		return state, i18n.Errorf("failed to read download recovery checkpoint %s: %w", "下载恢复记录 %s 无法读取: %w", path, err)
	}
	return state, nil
}

func readCheckpointOrReset(root *os.Root, part, statePath string) (checkpoint, error) {
	state, err := readCheckpoint(statePath)
	if err == nil {
		return state, nil
	}
	var syntaxErr *json.SyntaxError
	if !errors.As(err, &syntaxErr) && !errors.Is(err, io.ErrUnexpectedEOF) {
		return checkpoint{}, err
	}
	if raw, readErr := os.ReadFile(statePath); readErr == nil {
		compact := strings.ReplaceAll(strings.ToLower(string(raw)), " ", "")
		if strings.Contains(compact, `"queue_pending":true`) {
			return checkpoint{}, err
		}
	}
	_ = root.Remove(part)
	_ = os.Remove(statePath)
	return checkpoint{}, nil
}

func writeCheckpoint(path string, state checkpoint, syncDisk bool) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".flacdownloader-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	encoder := json.NewEncoder(file)
	encoder.SetIndent("", "  ")
	err = encoder.Encode(state)
	if err == nil && syncDisk {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return replace.File(file.Name(), path)
}

func coverExtension(mime string) string {
	switch strings.ToLower(strings.TrimSpace(mime)) {
	case "image/jpeg":
		return ".jpg"
	case "image/png":
		return ".png"
	default:
		return ""
	}
}

func albumCoverExists(root *os.Root, dir string) (bool, error) {
	for _, name := range []string{"cover.jpg", "cover.png"} {
		_, err := root.Lstat(filepath.Join(dir, name))
		if err == nil {
			return true, nil
		}
		if !errors.Is(err, os.ErrNotExist) {
			return false, err
		}
	}
	return false, nil
}

func saveAlbumCover(root *os.Root, dir string, cover metadata.Cover) error {
	ext := coverExtension(cover.MIME)
	if ext == "" || len(cover.Data) == 0 {
		return nil
	}
	if exists, err := albumCoverExists(root, dir); err != nil || exists {
		return err
	}
	tmpPath := filepath.Join(dir, ".flacdownloader-cover-"+rand.Text()+".tmp")
	file, err := root.OpenFile(tmpPath, os.O_EXCL|os.O_CREATE|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = root.Remove(tmpPath)
		}
	}()
	if _, err := file.Write(cover.Data); err != nil {
		_ = file.Close()
		return err
	}
	if err := errors.Join(file.Sync(), file.Close()); err != nil {
		return err
	}

	publishMu.Lock()
	defer publishMu.Unlock()
	if exists, err := albumCoverExists(root, dir); err != nil || exists {
		return err
	}
	err = publishNew(root, tmpPath, filepath.Join(dir, "cover"+ext))
	if err == nil {
		committed = true
		return nil
	}
	if errors.Is(err, os.ErrExist) {
		return nil
	}
	return err
}

func (m *Manager) fetchEmbedCover(ctx context.Context, rawURL string) (metadata.Cover, error) {
	candidates := embedCoverURLs(rawURL)
	return m.Covers.Get(ctx, candidates[0], func(fetchCtx context.Context) (metadata.Cover, error) {
		var lastErr error
		for _, candidate := range candidates {
			if err := fetchCtx.Err(); err != nil {
				return metadata.Cover{}, err
			}
			if candidate != candidates[0] {
				if cached, ok := m.Covers.Peek(candidate); ok {
					return cached, nil
				}
			}
			data, err := m.Site.Cover(fetchCtx, candidate)
			if err != nil {
				lastErr = err
				continue
			}
			cover, err := metadata.ReadCover(data)
			if err != nil {
				lastErr = err
				continue
			}
			return cover, nil
		}
		return metadata.Cover{}, lastErr
	})
}

var lastLockPrune atomic.Int64

func pruneStaleLocks(stateDir, activeName string) {
	now := time.Now()
	prev := lastLockPrune.Load()
	if prev != 0 && now.Sub(time.Unix(prev, 0)) < 10*time.Minute {
		return
	}
	if !lastLockPrune.CompareAndSwap(prev, now.Unix()) {
		return
	}
	entries, err := os.ReadDir(stateDir)
	if err != nil {
		return
	}
	cutoff := now.Add(-24 * time.Hour)
	for _, entry := range entries {
		name := entry.Name()
		if name == activeName || !strings.HasSuffix(name, ".lock") {
			continue
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.ModTime().After(cutoff) {
			continue
		}
		stateFile := filepath.Join(stateDir, strings.TrimSuffix(name, ".lock")+".json")
		if _, err := os.Stat(stateFile); err == nil {
			continue
		}
		lockPath := filepath.Join(stateDir, name)
		lf, err := os.OpenFile(lockPath, os.O_RDWR, 0600)
		if err != nil {
			continue
		}
		if err := lock(lf); err != nil {
			_ = lf.Close()
			continue
		}
		if !verifyLockInode(lf, lockPath) {
			_ = lf.Close()
			continue
		}
		if _, err := os.Stat(stateFile); err == nil {
			_ = lf.Close()
			continue
		}
		removeLockedFile(lf, lockPath)
	}
}
