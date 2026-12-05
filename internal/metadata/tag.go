package metadata

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	"flacdownloader/internal/site"
)

type Cover struct {
	Data                 []byte
	MIME                 string
	Width, Height, Depth int
}

func ReadCover(data []byte) (Cover, error) {
	cfg, format, err := image.DecodeConfig(bytes.NewReader(data))
	if err != nil || (format != "jpeg" && format != "png") ||
		cfg.Width < 1 || cfg.Height < 1 || cfg.Width > 12000 || cfg.Height > 12000 ||
		int64(cfg.Width)*int64(cfg.Height) > 40_000_000 || len(data) > 8<<20 {
		return Cover{}, errors.New("封面须为有效的 JPEG 或 PNG")
	}
	if _, _, err := image.Decode(bytes.NewReader(data)); err != nil {
		return Cover{}, errors.New("封面图像不完整")
	}
	depth := 24
	if format == "png" && len(data) > 25 {
		channels := map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
		depth = int(data[24]) * channels[data[25]]
	}
	return Cover{data, "image/" + format, cfg.Width, cfg.Height, depth}, nil
}

type field struct {
	key, frame string
	values     []string
}

func fields(m site.Metadata) []field {
	artists := append([]string(nil), m.Artists...)
	if len(artists) == 0 {
		artists = []string{m.Artist}
	}
	list := []field{{"ARTIST", "TPE1", artists}}
	appendField := func(key, frame, value string) {
		if value != "" {
			list = append(list, field{key, frame, []string{value}})
		}
	}
	appendField("TITLE", "TIT2", m.Title)
	appendField("ALBUM", "TALB", m.Album)
	appendField("ALBUMARTIST", "TPE2", m.AlbumArtist)
	appendField("DATE", "TDRC", m.Date)
	appendField("TRACKNUMBER", "TRCK", string(m.Track))
	appendField("TRACKTOTAL", "", string(m.TrackTotal))
	appendField("DISCNUMBER", "TPOS", string(m.Disc))
	appendField("DISCTOTAL", "", string(m.DiscTotal))
	appendField("GENRE", "TCON", m.Genre)
	appendField("LABEL", "TPUB", m.Label)
	appendField("ISRC", "TSRC", m.ISRC)
	appendField("BARCODE", "TXXX", string(m.Barcode))
	appendField("COPYRIGHT", "TCOP", m.Copyright)
	appendField("COMPOSER", "TCOM", m.Composer)
	appendField("PRODUCER", "TXXX", m.Producer)
	appendField("WORK", "TXXX", m.Work)
	appendField("SOURCE", "TXXX", m.Source)
	appendField("SOURCE_ID", "TXXX", string(m.SourceID))
	appendField("BPM", "TBPM", string(m.BPM))
	appendField("DURATION", "TXXX", string(m.Duration))
	if m.Explicit != nil {
		value := "0"
		if *m.Explicit {
			value = "1"
		}
		appendField("EXPLICIT", "TXXX", value)
	}
	for i := range list {
		for j, value := range list[i].values {
			list[i].values[j] = strings.ReplaceAll(strings.ToValidUTF8(value, "�"), "\x00", "")
		}
	}
	if len(list[0].values) == 1 && list[0].values[0] == "" {
		return list[1:]
	}
	return list
}

var ErrAudio = errors.New("文件不是完整的 FLAC 或 MP3 音频")

func Detect(r io.ReadSeeker) (string, error) {
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	var magic [10]byte
	if _, err := io.ReadFull(r, magic[:]); err != nil {
		return "", ErrAudio
	}
	if _, err := r.Seek(0, io.SeekStart); err != nil {
		return "", err
	}
	b := bufio.NewReader(r)
	if string(magic[:4]) == "fLaC" {
		if _, err := readFLAC(b); err != nil {
			return "", err
		}
		return ".flac", nil
	}
	if _, _, err := readID3(b); err != nil {
		return "", err
	}
	return ".mp3", nil
}

// Write copies the encoded audio unchanged, then reads back the new tags.
func Write(ctx context.Context, src io.ReadSeeker, dst io.ReadWriteSeeker, ext string, m site.Metadata, cover Cover) error {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReader(src)
	list := fields(m)
	var verify func(*bufio.Reader) error
	switch ext {
	case ".flac":
		blocks, err := readFLAC(r)
		if err != nil {
			return err
		}
		blocks, err = flacTags(blocks, list, cover)
		if err != nil {
			return err
		}
		if err := writeFLAC(dst, blocks); err != nil {
			return err
		}
		verify = func(out *bufio.Reader) error {
			actual, err := readFLAC(out)
			if err != nil {
				return err
			}
			if len(actual) != len(blocks) {
				return errors.New("FLAC 标签块数量不一致")
			}
			for i := range actual {
				if actual[i].kind != blocks[i].kind || !bytes.Equal(actual[i].data, blocks[i].data) {
					return errors.New("FLAC 标签读回与写入不一致")
				}
			}
			return nil
		}
	case ".mp3":
		version, raw, err := readID3(r)
		if err != nil {
			return err
		}
		tags, err := mp3Tags(version, raw, list, m, cover)
		if err != nil {
			return err
		}
		if err := writeID3(dst, version, tags); err != nil {
			return err
		}
		verify = func(out *bufio.Reader) error {
			v, actual, err := readID3(out)
			if err != nil {
				return err
			}
			if version != v || !bytes.Equal(actual, tags) {
				return errors.New("ID3 标签读回与写入不一致")
			}
			return nil
		}
	default:
		return ErrAudio
	}
	if _, err := io.Copy(dst, contextReader{ctx, r}); err != nil {
		return err
	}
	if _, err := dst.Seek(0, io.SeekStart); err != nil {
		return err
	}
	return verify(bufio.NewReader(dst))
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	return r.r.Read(p)
}
