package download

import (
	"context"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

// DirectTarget describes the resolved download tasks for a track or album URL.
type DirectTarget struct {
	Tasks              []Task
	Format             site.Format
	Label              string
	SkippedUnavailable int
}

// ResolveDirectURL resolves a Qobuz, TIDAL, or Deezer track or album URL into
// downloadable tasks using the given quality policy.
func ResolveDirectURL(ctx context.Context, client *site.Client, rawURL, policy string) (DirectTarget, error) {
	target := site.ClassifyURL(rawURL)
	switch target.Kind {
	case site.URLUnknown:
		return DirectTarget{}, i18n.Error(
			"unsupported URL: please provide a Qobuz, TIDAL, or Deezer track or album URL",
			"不支持的链接：请提供 Qobuz、TIDAL 或 Deezer 的单曲或专辑链接",
		)
	case site.URLUnsupportedAlbum:
		return DirectTarget{}, i18n.Error(
			"Deezer album URLs are not supported yet (use Qobuz/TIDAL albums or single track URLs)",
			"暂不支持 Deezer 专辑直链（请使用 Qobuz/TIDAL 专辑链接或单曲链接）",
		)
	case site.URLAlbum:
		album, opts, err := client.AlbumWithFormats(ctx, target.Source, target.AlbumID)
		if err != nil {
			return DirectTarget{}, err
		}
		available := album.AvailableTracks()
		if len(available) == 0 {
			return DirectTarget{}, i18n.Error(
				"all tracks in this album are unavailable in the current region",
				"该专辑所有曲目在当前地区均不可用",
			)
		}
		if len(opts) == 0 {
			opts = album.Formats()
		}
		format, ok := site.SelectFormat(opts, policy)
		if !ok {
			return DirectTarget{}, i18n.Error(
				"no downloadable format available for this album",
				"此专辑没有可下载的音质格式",
			)
		}
		tasks := make([]Task, 0, len(available))
		for _, t := range available {
			alb := album
			tasks = append(tasks, Task{Track: t, Format: format, Album: &alb})
		}
		label := album.Title
		if album.Artist != "" {
			label = album.Artist + " - " + label
		}
		return DirectTarget{
			Tasks:              tasks,
			Format:             format,
			Label:              label,
			SkippedUnavailable: len(album.Tracks) - len(available),
		}, nil
	}

	track, err := client.Resolve(ctx, target.Source, rawURL)
	if err != nil {
		return DirectTarget{}, err
	}
	if !track.Available() {
		return DirectTarget{}, i18n.Error(
			"this track is unavailable in the current region",
			"此曲在当前地区不可用",
		)
	}
	opts, err := client.Formats(ctx, track)
	if err != nil {
		return DirectTarget{}, err
	}
	format, ok := site.SelectFormat(opts, policy)
	if !ok {
		return DirectTarget{}, i18n.Error(
			"no downloadable format available for this track",
			"此曲目没有可下载的音质格式",
		)
	}
	label := track.Title
	if track.Artist != "" {
		label = track.Artist + " - " + label
	}
	return DirectTarget{
		Tasks:  []Task{{Track: track, Format: format}},
		Format: format,
		Label:  label,
	}, nil
}
