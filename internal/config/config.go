package config

import (
	_ "embed"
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

const (
	DefaultTrackTemplate = "%artist - %title"
	DefaultAlbumTemplate = "%artist - %album/%track. %artist - %title"
)

type Config struct {
	FDSP                           string `yaml:"fd_sp"`
	OutputDir                      string `yaml:"output_dir"`
	PreferPolicy                   string `yaml:"prefer_policy"`
	TrackTemplate                  string `yaml:"track_template"`
	AlbumTemplate                  string `yaml:"album_template"`
	RequestIntervalMS              int    `yaml:"request_interval_ms"`
	DownloadConcurrency            int    `yaml:"download_concurrency"`
	CFBypassForScrapingServer      string `yaml:"cf_bypass_for_scraping_server"`
	CFBypassForScrapingServerToken string `yaml:"cf_bypass_for_scraping_server_token"`
}

func Defaults() Config {
	return Config{
		OutputDir:           "~/Music",
		TrackTemplate:       DefaultTrackTemplate,
		AlbumTemplate:       DefaultAlbumTemplate,
		RequestIntervalMS:   300,
		DownloadConcurrency: 2,
	}
}

func NormalizePreferPolicy(raw string) (string, error) {
	v := strings.ToLower(strings.TrimSpace(raw))
	switch v {
	case "", "max", "flac_high", "flac_cd", "mp3_320", "mp3_128":
		return v, nil
	default:
		return "", i18n.Errorf(
			"prefer_policy must be one of max, flac_high, flac_cd, mp3_320, mp3_128 (got %q)",
			"prefer_policy 必须是 max、flac_high、flac_cd、mp3_320 或 mp3_128（当前为 %q）",
			raw,
		)
	}
}

func PreferPolicyLabel(policy string) string {
	switch strings.ToLower(strings.TrimSpace(policy)) {
	case "max":
		return "MAX"
	case "flac_high":
		return "FLAC HIGH"
	case "flac_cd":
		return "FLAC CD"
	case "mp3_320":
		return "MP3 320"
	case "mp3_128":
		return "MP3 128"
	default:
		return ""
	}
}

func ValidateTrackTemplate(tmpl string) error {
	t := strings.TrimSpace(tmpl)
	if t == "" {
		return i18n.Error("track_template cannot be empty", "track_template 不能为空")
	}
	if strings.ContainsAny(t, `/\`) {
		return i18n.Error("track_template cannot contain path separators", "track_template 不能包含路径分隔符")
	}
	if t == "." || t == ".." {
		return i18n.Error("track_template is invalid", "track_template 无效")
	}
	return nil
}

func ValidateAlbumTemplate(tmpl string) error {
	t := strings.TrimSpace(tmpl)
	if t == "" {
		return i18n.Error("album_template cannot be empty", "album_template 不能为空")
	}
	if strings.Contains(t, `\`) {
		return i18n.Error("album_template must use '/' as folder separator", "album_template 请使用 '/' 作为文件夹分隔符")
	}
	if strings.HasPrefix(t, "/") || strings.HasSuffix(t, "/") {
		return i18n.Error("album_template cannot start or end with '/'", "album_template 不能以 '/' 开头或结尾")
	}
	parts := strings.Split(t, "/")
	for i, part := range parts {
		seg := strings.TrimSpace(part)
		if seg == "" || seg == "." || seg == ".." {
			return i18n.Error("album_template contains an invalid path segment", "album_template 包含无效的路径段")
		}
		if i < len(parts)-1 && (strings.Contains(seg, "%track") || strings.Contains(seg, "%title")) {
			return i18n.Error("album_template folder segments cannot contain %track or %title", "album_template 的文件夹层级不能包含 %track 或 %title")
		}
	}
	return nil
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
	if _, err := NormalizePreferPolicy(c.PreferPolicy); err != nil {
		return err
	}
	if err := ValidateTrackTemplate(c.TrackTemplate); err != nil {
		return err
	}
	if err := ValidateAlbumTemplate(c.AlbumTemplate); err != nil {
		return err
	}
	switch {
	case strings.TrimSpace(c.OutputDir) == "":
		return i18n.Error("output_dir cannot be empty", "下载目录不能为空")
	case c.RequestIntervalMS < 0 || c.RequestIntervalMS > int(24*time.Hour/time.Millisecond):
		return i18n.Error("request_interval_ms must be between 0 and 86400000", "request_interval_ms 必须在 0 到 86400000 之间")
	case c.DownloadConcurrency < 1:
		return i18n.Error("download_concurrency must be at least 1", "download_concurrency 必须大于或等于 1")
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
	doc, err := readLimitedYAML(file)
	if err == nil {
		err = doc.Decode(&cfg)
	}
	if err != nil {
		return Config{}, i18n.Errorf("read config %s: %w", "读取配置 %s: %w", path, err)
	}
	if err := cfg.Validate(); err != nil {
		return Config{}, err
	}
	cfg.PreferPolicy, _ = NormalizePreferPolicy(cfg.PreferPolicy)
	return cfg, nil
}

func (p Paths) LoadConfig() (Config, error) {
	return Load(p.Config)
}

//go:embed config.example.yaml
var defaultConfigTemplate string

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
	return writePrivateExclusive(path, defaultConfigTemplate)
}

func writePrivateExclusive(path, content string) (bool, error) {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0700); err != nil {
		return false, err
	}
	tmp, err := os.CreateTemp(dir, ".flacdownloader-*.tmp")
	if err != nil {
		return false, err
	}
	tmpName := tmp.Name()
	defer func() { _ = os.Remove(tmpName) }()
	if _, err := io.WriteString(tmp, content); err != nil {
		_ = tmp.Close()
		return false, err
	}
	if err := errors.Join(tmp.Sync(), tmp.Close()); err != nil {
		return false, err
	}
	if err := os.Link(tmpName, path); err == nil {
		return true, nil
	} else if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if errors.Is(err, os.ErrExist) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	if _, err := io.WriteString(f, content); err != nil {
		_ = f.Close()
		_ = os.Remove(path)
		return false, err
	}
	if err := errors.Join(f.Sync(), f.Close()); err != nil {
		_ = os.Remove(path)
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
