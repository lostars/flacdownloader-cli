package config

import (
	"encoding/base64"
	"errors"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestExpiry(t *testing.T) {
	now := time.Date(2026, time.January, 1, 0, 0, 0, 0, time.UTC)
	tok := func(n int64) string {
		return base64.RawURLEncoding.EncodeToString([]byte(strconv.FormatInt(n, 10)+":192.0.2.1:abc")) + ".test"
	}
	expiry, err := Expiry(" " + tok(now.Unix()) + "\n")
	if err != nil || !expiry.Equal(now) {
		t.Fatalf("%v %v", expiry, err)
	}
	for _, invalid := range []string{"", "head", "_aaa.$x", tok(-1), tok(253402300800), tok(now.Unix()) + ".extra"} {
		if _, err := Expiry(invalid); err == nil {
			t.Fatalf("accepted %q", invalid)
		}
	}
}

func TestLocate(t *testing.T) {
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	cache := filepath.Join(home, "custom-cache")
	t.Setenv("XDG_CONFIG_HOME", "relative")
	t.Setenv("XDG_CACHE_HOME", cache)
	t.Setenv("XDG_STATE_HOME", "")
	got, err := Locate("")
	if err != nil {
		t.Fatal(err)
	}
	if got.Config != filepath.Join(home, ".config", "flacdownloader", "config.yaml") ||
		got.State != filepath.Join(home, ".local", "state", "flacdownloader") ||
		got.Cache != filepath.Join(cache, "flacdownloader") {
		t.Fatalf("%+v", got)
	}
	override := filepath.Join(home, "custom.yaml")
	got, err = Locate(override)
	if err != nil || got.Config != override {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestConfigSaveAndDefaults(t *testing.T) {
	path := filepath.Join(t.TempDir(), "private", "config.yaml")
	cfg, err := Load(path)
	if err != nil || cfg.AlbumTrackIntervalMS != 1200 || cfg.RequestIntervalMS != 1000 {
		t.Fatalf("%+v %v", cfg, err)
	}
	if err := os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("# 专辑间隔\nalbum_track_interval_ms: 0 # 保留行尾注释\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.AlbumTrackIntervalMS != 0 || cfg.RequestIntervalMS != 1000 {
		t.Fatalf("%+v %v", cfg, err)
	}
	cfg.FDSP = "fake-for-configuration-test"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	cfg.FDSP = "new-fake"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	loaded, err := Load(path)
	if err != nil || loaded != cfg {
		t.Fatalf("%+v %v", loaded, err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if runtime.GOOS != "windows" && info.Mode().Perm() != 0600 {
		t.Fatal(info.Mode())
	}
	content, err := os.ReadFile(path)
	if err != nil || !strings.Contains(string(content), "fd_sp: new-fake") ||
		!strings.Contains(string(content), "# 专辑间隔") || !strings.Contains(string(content), "# 保留行尾注释") {
		t.Fatalf("expected YAML and preserved comments: %q %v", content, err)
	}
	invalid := cfg
	invalid.AlbumTrackIntervalMS = -1
	if err := Save(path, invalid); err == nil {
		t.Fatal("accepted negative interval")
	}
	still, err := Load(path)
	if err != nil || still != cfg {
		t.Fatalf("%+v %v", still, err)
	}
	if err := os.WriteFile(path, []byte("{}\n---\n{}\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := Load(path); err == nil {
		t.Fatal("accepted trailing YAML document")
	}
}

func TestConfigurationExample(t *testing.T) {
	if cfg, err := Load("config.example.yaml"); err != nil || cfg != Defaults() {
		t.Fatalf("config.example.yaml = %+v, %v", cfg, err)
	}
}

func TestCredentialUpdatePreservesConfiguredServer(t *testing.T) {
	const address = "https://example.test"
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("cf_bypass_for_scraping_server: "+address+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.CFBypassForScrapingServer != address {
		t.Fatalf("configured server = %q, err = %v", cfg.CFBypassForScrapingServer, err)
	}
	cfg.FDSP = "fake-for-configuration-test"
	if err := Save(path, cfg); err != nil {
		t.Fatal(err)
	}
	if saved, err := Load(path); err != nil || saved != cfg {
		t.Fatalf("saved configuration differs from input: %v", err)
	}
}

func TestDownloadConcurrencyConfig(t *testing.T) {
	path := filepath.Join(t.TempDir(), "config.yaml")
	if err := os.WriteFile(path, []byte("site_download_concurrency: 3\nsource_download_concurrency: 1\n"), 0600); err != nil {
		t.Fatal(err)
	}
	cfg, err := Load(path)
	if err != nil || cfg.SiteDownloadConcurrency != 3 || cfg.SourceDownloadConcurrency != 1 {
		t.Fatalf("config = %+v, err = %v", cfg, err)
	}
	for _, field := range []string{"site_download_concurrency", "source_download_concurrency"} {
		if err := os.WriteFile(path, []byte(field+": 0\n"), 0600); err != nil {
			t.Fatal(err)
		}
		if _, err := Load(path); err == nil || !strings.Contains(err.Error(), field) {
			t.Fatalf("did not reject a zero limit for %s: %v", field, err)
		}
	}
}

func TestWritePrivateFailureKeepsDestination(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "config.yaml")
	if err := os.WriteFile(path, []byte("original"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := writePrivate(path, func(io.Writer) error { return errors.New("encode failed") }); err == nil {
		t.Fatal("unexpected success")
	}
	content, err := os.ReadFile(path)
	if err != nil || string(content) != "original" {
		t.Fatalf("%q %v", content, err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if strings.HasSuffix(file.Name(), ".tmp") {
			t.Fatal("temporary file leaked")
		}
	}
}

func TestEnsureDefaultCreatesValidConfigOnce(t *testing.T) {
	path := filepath.Join(t.TempDir(), "nested", "config.yaml")

	created, err := EnsureDefault(path)
	if err != nil || !created {
		t.Fatalf("first EnsureDefault = (%v, %v), want (true, nil)", created, err)
	}
	raw, err := os.ReadFile(path)
	if err != nil || string(raw) != defaultConfigTemplate {
		t.Fatalf("generated config does not match config.example.yaml: err=%v", err)
	}
	cfg, err := Load(path)
	if err != nil || cfg != Defaults() || cfg.OutputDir != "~/Music" {
		t.Fatalf("loaded default config = %+v, err=%v", cfg, err)
	}
	if runtime.GOOS != "windows" {
		info, err := os.Stat(path)
		if err != nil || info.Mode().Perm() != 0600 {
			t.Fatalf("default config permissions = %v, err=%v", info.Mode(), err)
		}
	}

	// Existing file must not be overwritten.
	if err := os.WriteFile(path, []byte("output_dir: ./custom\n"), 0600); err != nil {
		t.Fatal(err)
	}
	created, err = EnsureDefault(path)
	if err != nil || created {
		t.Fatalf("second EnsureDefault = (%v, %v), want (false, nil)", created, err)
	}
	cfg, err = Load(path)
	if err != nil || cfg.OutputDir != "./custom" {
		t.Fatalf("EnsureDefault overwrote existing config: %+v, err=%v", cfg, err)
	}
}

func TestExpandPath(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil {
		t.Skip(err)
	}
	cases := []struct {
		in   string
		want string
	}{
		{in: "~", want: home},
		{in: "~/Music", want: filepath.Join(home, "Music")},
		{in: `~\Music`, want: filepath.Join(home, "Music")},
		{in: "./downloads", want: "./downloads"},
		{in: "~other/music", want: "~other/music"},
	}
	for _, tc := range cases {
		got, err := ExpandPath(tc.in)
		if err != nil || got != tc.want {
			t.Fatalf("ExpandPath(%q) = (%q, %v), want (%q, nil)", tc.in, got, err, tc.want)
		}
	}
}
