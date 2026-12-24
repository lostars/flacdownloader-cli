# Flac Downloader CLI

English | [简体中文](README.zh-CN.md)

A terminal client for Flac Downloader built with Go and Bubble Tea v2. Supports Qobuz tracks & albums, TIDAL tracks & albums, Deezer direct & queued downloads, and regional/platform Top Charts.

## Features

- **Multi-source Search & Direct Links**: Search or paste track/album URLs for **Qobuz**, **TIDAL**, and **Deezer**; browse regional and platform **Top Charts** (`Ctrl+T`).
- **Responsive Terminal UI**: Adapts cleanly to terminal size and light/dark themes, with wide-screen split-pane metadata & cover previews and unified inline popups (quality selector, keybindings help, exit confirmation).
- **Terminal Cover Art**: Renders crisp album art natively via Kitty Graphics (Ghostty, Kitty), iTerm2 inline images (`OSC 1337` in iTerm2, WezTerm, graphics-capable Termux), or Sixel (`DA1` auto-detection, including over SSH with `XTVERSION` and automatic TrueColor upgrade), and displays a localized notice instead of blocky characters in terminals without graphics support.
- **Metadata & High-Res Cover Embedding**: Writes FLAC Vorbis Comments / MP3 ID3v2 tags and embeds artwork automatically (original `_org.jpg` for Qobuz, automatic `origin.jpg` → `1280x1280.jpg` → `640x640.jpg` upgrade for TIDAL, `cover_xl` for Deezer).
- **Resumable Background Queue**: Concurrent site/source download slots, per-album track pacing, HTTP 429 `Retry-After` handling, conflict resolution (Skip / Overwrite), and persistent resume state across restarts.
- **Bilingual UI**: Automatically detects system locale following GNU gettext rules (`LC_ALL` → `LC_MESSAGES` → `LANG`, with `LANGUAGE` taking precedence unless the base locale is `C`/`POSIX`); displays Simplified Chinese on `zh*` locales and defaults to English otherwise.
- **Android / Termux Ready**: Static `CGO_ENABLED=0` `linux-arm64` binaries natively resolve DNS through Android `dnsproxyd` and detect Termux / Android CA certificate stores.

## Quick Start

Download the release archive for your OS and architecture, extract it, and run:

```sh
./flacdownloader                                            # interactive TUI
./flacdownloader <track_or_album_url> [-q flac_cd] [-o dir] # direct non-interactive download
```

On Windows:

```powershell
.\flacdownloader.exe
```

### CLI Flags

| Flag | Description |
| :--- | :--- |
| `<track_or_album_url>` | Optional Qobuz, TIDAL, or Deezer track/album URL for direct non-interactive download |
| `-q`, `--quality <policy>` | Quality policy for direct download (`max`, `flac_high`, `flac_cd`, `mp3_320`, `mp3_128`; defaults to `prefer_policy` or `max`) |
| `-o`, `--output <dir>` | Output directory override for direct download (defaults to `output_dir` in config) |
| `--overwrite` | Overwrite existing files in direct download mode (default: skip without prompting) |
| `--config <path>` | Path to the YAML configuration file |
| `-d`, `--debug` | Enable debug mode (shows `fd_sp` expiry countdown, remaining quota, and cover preview diagnostics) |
| `--version` | Print version and exit |

## Authentication

Downloads require either:
1. A valid `fd_sp` credential from the site's browser `localStorage` configured in `config.yaml`, **or**
2. A running [CloudflareBypassForScraping](https://github.com/sarperavci/CloudflareBypassForScraping) instance (`cf_bypass_for_scraping_server` and optional `cf_bypass_for_scraping_server_token`) for automatic lazy renewal when `fd_sp` expires or quota reaches `0`.

When a credential is rejected, affected jobs pause in the download queue without interrupting browsing; Cloudflare challenges and HTTP errors are shown in the job details pane.

## Keybindings

### Home & Search

| Key | Action |
| :--- | :--- |
| `Enter` | Search keywords or resolve pasted track/album URL |
| `Ctrl+S` | Toggle source / target picker (`1`–`6` to pick directly) |
| `Ctrl+T` | Open Top Charts |
| `↑` / `↓` | Browse persisted search history (latest 20) |
| `Esc` | Close picker, clear input, return to previous view, or quit on empty home |

### Lists, Albums & Popups

| Key | Action |
| :--- | :--- |
| `↑` / `↓` / `j` / `k` | Move cursor (`gg` / `G` top/bottom, `Ctrl+u` / `Ctrl+d` half-page, `PgUp` / `PgDn`, `Home` / `End`) |
| `Enter` | Open album or open quality selection popup |
| `Shift+Enter` / `d` | Download track or album immediately with `prefer_policy` (when configured) without opening the quality popup |
| `←` / `→` | Previous / next page (search results) or switch region / source (Top Charts) |
| `1`–`9` | Switch chart tab directly (Top Charts) or pick quality immediately (Quality popup) |
| `/` | Live local filter |
| `i` | Open full-page track/album details when terminal is too narrow for split preview (`i` / `Esc` to return) |
| `Space` / `v` / `a` / `u` | Toggle track & advance / visual range select / toggle all / clear all (Album detail) |

### Download Queue & Global

| Key | Action |
| :--- | :--- |
| `Tab` | Toggle download queue from any view |
| `Enter` | Resolve file conflict in queue (`s` Skip / `o` Overwrite / `S` Skip All in job / `O` Overwrite All in job) |
| `x` / `r` / `R` | Cancel job (keeps partial files) / retry selected job / retry all failed or canceled jobs |
| `Backspace` / `Delete` / `c` | Delete selected job (cleans temp files if unfinished, keeps downloaded audio) / clear all completed jobs (with confirmation) |
| `s` | Jump to search page (from non-input views) |
| `?` | Show keybindings help popup |
| `Esc` | Close popup, clear filter, cancel loading, or go back |
| `q` / `Ctrl+C` | Quit (`Ctrl+C` twice while stopping downloads forces immediate exit) |

## Configuration

Default paths follow XDG conventions:
- **Config file**: `$XDG_CONFIG_HOME/flacdownloader/config.yaml` (fallback: `~/.config/flacdownloader/config.yaml`). When launched without `--config` and no file exists at the default path, a default config file (with `output_dir: ~/Music`) is generated automatically.
- **Resume state**: `$XDG_STATE_HOME/flacdownloader/downloads` (fallback: `~/.local/state/flacdownloader/downloads`); stale checkpoints older than 30 days are cleaned asynchronously on TUI startup
- **App state**: `$XDG_STATE_HOME/flacdownloader/state.json` (versioned JSON storing persisted search history and download queue jobs)

See [config.example.yaml](internal/config/config.example.yaml) for a full template.

| Option | Default | Description |
| :--- | :--- | :--- |
| `fd_sp` | `""` | Site download credential; updated automatically on renewal |
| `cf_bypass_for_scraping_server` | `""` | Optional CloudflareBypassForScraping server URL |
| `cf_bypass_for_scraping_server_token` | `""` | Optional bearer token for the bypass server |
| `output_dir` | `~/Music` | Output directory (`~` expands to user home; relative paths resolve from launch working directory) |
| `prefer_policy` | `""` | Preferred quality policy (`max`, `flac_high`, `flac_cd`, `mp3_320`, `mp3_128`); auto-downgrades to closest available quality |
| `track_template` | `%artist - %title` | Single-track filename template (`%artist`, `%title`, `%track`, `%album`, `%year`) |
| `album_template` | `%artist - %album/%track. %artist - %title` | Album folder & filename template (`/` separates folders; `%track`/`%title` allowed in filename only) |
| `request_interval_ms` | `300` | Minimum interval between FlacDownloader site API requests for rate-limit protection (`0` disables) |
| `download_concurrency` | `2` | Maximum concurrent track downloads (min `1`) |

## Development

Requires Go 1.27 or newer.

```sh
make dev                    # download modules and build for host platform
make run                    # build and run locally
make check                  # run offline unit tests and go vet
make ci                     # run check + cross-build (linux/darwin/windows, amd64/arm64)
make release VERSION=v0.1.0 # package release archives and SHA256SUMS
```

`make check` tests site APIs, resumable transfers, metadata tagging, Android DNS/CA helpers, and TUI flows offline. GitHub Actions releases reuse the same Make rules to build archives, `SHA256SUMS`, and changelogs from commits since the previous tag.
