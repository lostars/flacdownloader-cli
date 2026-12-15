package config

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"time"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/replace"
)

type Paths struct {
	Config string
	State  string
	Cache  string
}

func Locate(configPath string) (Paths, error) {
	home, err := os.UserHomeDir()
	if err != nil {
		return Paths{}, err
	}
	base := func(key, fallback string) string {
		if dir := os.Getenv(key); filepath.IsAbs(dir) {
			return filepath.Join(dir, "flacdownloader")
		}
		return filepath.Join(home, fallback, "flacdownloader")
	}
	if configPath == "" {
		dir := base("XDG_CONFIG_HOME", ".config")
		configPath = filepath.Join(dir, "config.yaml")
	}
	path, err := filepath.Abs(configPath)
	return Paths{
		Config: path,
		State:  base("XDG_STATE_HOME", ".local/state"),
		Cache:  base("XDG_CACHE_HOME", ".cache"),
	}, err
}

type Config struct {
	FDSP                           string `yaml:"fd_sp"`
	OutputDir                      string `yaml:"output_dir"`
	AlbumTrackIntervalMS           int    `yaml:"album_track_interval_ms"`
	RequestIntervalMS              int    `yaml:"request_interval_ms"`
	SiteDownloadConcurrency        int    `yaml:"site_download_concurrency"`
	SourceDownloadConcurrency      int    `yaml:"source_download_concurrency"`
	CFBypassForScrapingServer      string `yaml:"cf_bypass_for_scraping_server"`
	CFBypassForScrapingServerToken string `yaml:"cf_bypass_for_scraping_server_token"`
}

func Defaults() Config {
	return Config{
		OutputDir: "~/Music", AlbumTrackIntervalMS: 1200, RequestIntervalMS: 1000,
		SiteDownloadConcurrency: 2, SourceDownloadConcurrency: 2,
	}
}

// ExpandPath expands a leading ~ (or ~/ / ~\) to the current user's home directory.
func ExpandPath(path string) (string, error) {
	if path == "~" {
		return os.UserHomeDir()
	}
	if strings.HasPrefix(path, "~/") || strings.HasPrefix(path, `~\`) {
		home, err := os.UserHomeDir()
		if err != nil {
			return "", err
		}
		return filepath.Join(home, path[2:]), nil
	}
	return path, nil
}

func (c Config) Validate() error {
	switch {
	case strings.TrimSpace(c.OutputDir) == "":
		return i18n.Error("output_dir cannot be empty", "下载目录不能为空")
	case c.AlbumTrackIntervalMS < 0 || c.AlbumTrackIntervalMS > int(24*time.Hour/time.Millisecond):
		return i18n.Error("album_track_interval_ms must be between 0 and 86400000", "album_track_interval_ms 必须在 0 到 86400000 之间")
	case c.RequestIntervalMS < 1 || c.RequestIntervalMS > int(24*time.Hour/time.Millisecond):
		return i18n.Error("request_interval_ms must be between 1 and 86400000", "request_interval_ms 必须在 1 到 86400000 之间")
	case c.SiteDownloadConcurrency < 1:
		return i18n.Error("site_download_concurrency must be at least 1", "site_download_concurrency 必须大于或等于 1")
	case c.SourceDownloadConcurrency < 1:
		return i18n.Error("source_download_concurrency must be at least 1", "source_download_concurrency 必须大于或等于 1")
	default:
		return nil
	}
}

var saveMu sync.Mutex

func Load(path string) (Config, error) {
	cfg := Defaults()
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer func() { _ = file.Close() }()
	doc, err := yamlDocument(io.LimitReader(file, configLimit))
	if err == nil {
		err = doc.Decode(&cfg)
	}
	if err != nil {
		return Config{}, i18n.Errorf("read config %s: %w", "读取配置 %s: %w", path, err)
	}
	return cfg, cfg.Validate()
}

func (p Paths) LoadConfig() (Config, error) {
	return Load(p.Config)
}

func defaultConfigTemplate() string {
	return i18n.T(
`# Site download credential obtained from browser localStorage.
fd_sp: ""

# Optional CloudflareBypassForScraping server for automatic fd_sp renewal.
cf_bypass_for_scraping_server: ""
cf_bypass_for_scraping_server_token: ""

# Download directory. Supports leading ~ for home directory; relative paths resolve from launch working directory.
output_dir: ~/Music

# Minimum delay between starting consecutive tracks in an album (ms). Set 0 to disable.
album_track_interval_ms: 1200

# Minimum interval between requests to the same host (ms, min 1).
request_interval_ms: 1000

# Max concurrent audio downloads via FlacDownloader domains (proxy and queued files).
site_download_concurrency: 2

# Max concurrent audio downloads directly from streaming CDNs (e.g., Qobuz CDN).
source_download_concurrency: 2
`,
`# 从浏览器 localStorage 获取的站点下载凭证。
fd_sp: ""

# 可选的 CloudflareBypassForScraping 自动验证服务（用于自动刷新 fd_sp）。
cf_bypass_for_scraping_server: ""
cf_bypass_for_scraping_server_token: ""

# 下载目录。支持 ~ 表示用户主目录；相对路径以启动 CLI 时的目录为基准。
output_dir: ~/Music

# 同一专辑相邻曲目启动的最短间隔，单位为毫秒。设为 0 可取消这个间隔。
album_track_interval_ms: 1200

# 同一站点或来源的请求之间的最小间隔，单位为毫秒，最小值为 1。
request_interval_ms: 1000

# FlacDownloader 自有域名及其子域名的同时音频下载数，包括代理和队列文件。
site_download_concurrency: 2

# 其他流媒体域名的同时音频下载数，例如直连 Qobuz CDN。
source_download_concurrency: 2
`,
	)
}

// EnsureDefault creates a default YAML configuration file at path if it does not
// already exist. Existing files are left untouched.
func EnsureDefault(path string) (bool, error) {
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	saveMu.Lock()
	defer saveMu.Unlock()
	if _, err := os.Stat(path); err == nil {
		return false, nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}
	content := defaultConfigTemplate()
	if err := writePrivate(path, func(w io.Writer) error {
		_, err := io.WriteString(w, content)
		return err
	}); err != nil {
		return false, err
	}
	return true, nil
}

const configLimit = 1 << 20

func Save(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	saveMu.Lock()
	defer saveMu.Unlock()
	return saveYAML(path, cfg)
}

func writePrivate(path string, encode func(io.Writer) error) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return err
	}
	file, err := os.CreateTemp(dir, ".flacdownloader-*.tmp")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(file.Name()) }()
	err = encode(file)
	if err == nil {
		err = file.Sync()
	}
	if err = errors.Join(err, file.Close()); err != nil {
		return err
	}
	return replace.File(file.Name(), path)
}

func Expiry(grant string) (time.Time, error) {
	grant = strings.TrimSpace(grant)
	head, tail, ok := strings.Cut(grant, ".")
	invalid := i18n.Error("invalid fd_sp format", "fd_sp 格式无效")
	if !ok || head == "" || tail == "" || len(grant) > 4096 || strings.ContainsAny(tail, ". \t\r\n") {
		return time.Time{}, invalid
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(head, "="))
	if err != nil {
		return time.Time{}, invalid
	}
	seconds, _, _ := strings.Cut(string(raw), ":")
	exp, err := strconv.ParseInt(seconds, 10, 64)
	if err != nil || exp <= 0 || exp > 253402300799 {
		return time.Time{}, invalid
	}
	return time.Unix(exp, 0), nil
}
