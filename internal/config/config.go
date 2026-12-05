package config

import (
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"

	"flacdownloader/internal/replace"
)

type Paths struct {
	Config string
	State  string
	Cache  string

	legacyConfig string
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
	var legacyConfig string
	if configPath == "" {
		dir := base("XDG_CONFIG_HOME", ".config")
		configPath = filepath.Join(dir, "config.yaml")
		legacyConfig = filepath.Join(dir, "config.json")
	}
	path, err := filepath.Abs(configPath)
	return Paths{
		Config:       path,
		State:        base("XDG_STATE_HOME", ".local/state"),
		Cache:        base("XDG_CACHE_HOME", ".cache"),
		legacyConfig: legacyConfig,
	}, err
}

type Config struct {
	FDSP                           string `json:"fd_sp,omitempty" yaml:"fd_sp"`
	OutputDir                      string `json:"output_dir" yaml:"output_dir"`
	AlbumTrackIntervalMS           int    `json:"album_track_interval_ms" yaml:"album_track_interval_ms"`
	RequestIntervalMS              int    `json:"request_interval_ms" yaml:"request_interval_ms"`
	SiteDownloadConcurrency        int    `json:"site_download_concurrency" yaml:"site_download_concurrency"`
	SourceDownloadConcurrency      int    `json:"source_download_concurrency" yaml:"source_download_concurrency"`
	CFBypassForScrapingServer      string `json:"cf_bypass_for_scraping_server" yaml:"cf_bypass_for_scraping_server"`
	CFBypassForScrapingServerToken string `json:"cf_bypass_for_scraping_server_token" yaml:"cf_bypass_for_scraping_server_token"`
}

func Defaults() Config {
	return Config{
		OutputDir: "./downloads", AlbumTrackIntervalMS: 1200, RequestIntervalMS: 1000,
		SiteDownloadConcurrency: 2, SourceDownloadConcurrency: 2,
	}
}

func (c Config) Validate() error {
	switch {
	case strings.TrimSpace(c.OutputDir) == "":
		return errors.New("下载目录不能为空")
	case c.AlbumTrackIntervalMS < 0 || c.AlbumTrackIntervalMS > int(24*time.Hour/time.Millisecond):
		return errors.New("album_track_interval_ms 必须在 0 到 86400000 之间")
	case c.RequestIntervalMS < 1 || c.RequestIntervalMS > int(24*time.Hour/time.Millisecond):
		return errors.New("request_interval_ms 必须在 1 到 86400000 之间")
	case c.SiteDownloadConcurrency < 1:
		return errors.New("site_download_concurrency 必须大于或等于 1")
	case c.SourceDownloadConcurrency < 1:
		return errors.New("source_download_concurrency 必须大于或等于 1")
	default:
		return nil
	}
}

func Load(path string) (Config, error) {
	return load(path, "")
}

func (p Paths) LoadConfig() (Config, error) {
	return load(p.Config, p.legacyConfig)
}

func load(path, fallback string) (Config, error) {
	cfg := Defaults()
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		if fallback != "" {
			return Load(fallback)
		}
		return cfg, nil
	}
	if err != nil {
		return cfg, err
	}
	defer func() { _ = file.Close() }()
	reader := io.LimitReader(file, configLimit)
	if strings.EqualFold(filepath.Ext(path), ".json") {
		err = decodeJSON(reader, &cfg)
	} else {
		var doc *yaml.Node
		doc, err = yamlDocument(reader)
		if err == nil {
			err = doc.Decode(&cfg)
		}
	}
	if err != nil {
		return Config{}, fmt.Errorf("读取配置 %s: %w", path, err)
	}
	return cfg, cfg.Validate()
}

const configLimit = 1 << 20

func decodeJSON(reader io.Reader, cfg *Config) error {
	decoder := json.NewDecoder(reader)
	if err := decoder.Decode(cfg); err != nil {
		return err
	}
	if err := decoder.Decode(new(any)); !errors.Is(err, io.EOF) {
		return errors.New("配置必须是单个 JSON 对象")
	}
	return nil
}

func Save(path string, cfg Config) error {
	if err := cfg.Validate(); err != nil {
		return err
	}
	if strings.EqualFold(filepath.Ext(path), ".json") {
		return WriteJSON(path, cfg)
	}
	return saveYAML(path, cfg)
}

// WriteJSON writes recovery data and explicitly selected JSON configuration files.
func WriteJSON(path string, value any) error {
	return writePrivate(path, func(writer io.Writer) error {
		encoder := json.NewEncoder(writer)
		encoder.SetIndent("", "  ")
		return encoder.Encode(value)
	})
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
	invalid := errors.New("fd_sp 格式无效")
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
