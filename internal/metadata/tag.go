package metadata

import (
	"bufio"
	"bytes"
	"context"
	"encoding/binary"
	"hash/crc32"
	"image"
	_ "image/jpeg"
	_ "image/png"
	"io"
	"strings"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

const copyBufferSize = 256 << 10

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
		return Cover{}, i18n.Error("cover must be a valid JPEG or PNG", "封面须为有效的 JPEG 或 PNG")
	}
	var valid bool
	switch format {
	case "png":
		valid = validPNG(data)
	case "jpeg":
		valid = validJPEG(data)
	}
	if !valid {
		return Cover{}, i18n.Error("cover image is incomplete", "封面图像不完整")
	}
	depth := 24
	if format == "png" && len(data) > 25 {
		channels := map[byte]int{0: 1, 2: 3, 3: 1, 4: 2, 6: 4}
		depth = int(data[24]) * channels[data[25]]
	}
	return Cover{data, "image/" + format, cfg.Width, cfg.Height, depth}, nil
}

func validPNG(data []byte) bool {
	const sig = "\x89PNG\r\n\x1a\n"
	if len(data) < len(sig)+12 || string(data[:len(sig)]) != sig {
		return false
	}
	pos := len(sig)
	var hasIHDR, hasIDAT bool
	for pos < len(data) {
		if len(data)-pos < 12 {
			return false
		}
		length := int(binary.BigEndian.Uint32(data[pos : pos+4]))
		if length < 0 || length > len(data)-pos-12 {
			return false
		}
		kind := string(data[pos+4 : pos+8])
		wantCRC := binary.BigEndian.Uint32(data[pos+8+length : pos+12+length])
		if crc32.ChecksumIEEE(data[pos+4:pos+8+length]) != wantCRC {
			return false
		}
		switch kind {
		case "IHDR":
			hasIHDR = true
		case "IDAT":
			hasIDAT = true
		case "IEND":
			return hasIHDR && hasIDAT && length == 0
		}
		pos += 12 + length
	}
	return false
}

func validJPEG(data []byte) bool {
	if len(data) < 4 || data[0] != 0xff || data[1] != 0xd8 {
		return false
	}
	pos := 2
	var hasSOF, hasSOS bool
	for pos < len(data) {
		if data[pos] != 0xff {
			return false
		}
		for pos < len(data) && data[pos] == 0xff {
			pos++
		}
		if pos >= len(data) {
			return false
		}
		marker := data[pos]
		pos++
		switch {
		case marker == 0xd9: // EOI
			return hasSOF && hasSOS
		case marker == 0x01 || (marker >= 0xd0 && marker <= 0xd7): // TEM / RST0-7
			continue
		}
		if pos+2 > len(data) {
			return false
		}
		segLen := int(binary.BigEndian.Uint16(data[pos : pos+2]))
		if segLen < 2 || pos+segLen > len(data) {
			return false
		}
		if (marker >= 0xc0 && marker <= 0xc3) || (marker >= 0xc5 && marker <= 0xc7) ||
			(marker >= 0xc9 && marker <= 0xcb) || (marker >= 0xcd && marker <= 0xcf) {
			hasSOF = true
		}
		pos += segLen
		if marker == 0xda { // SOS: scan entropy-coded data until next marker
			hasSOS = true
			for pos < len(data) {
				if data[pos] != 0xff {
					pos++
					continue
				}
				if pos+1 >= len(data) {
					return false
				}
				next := data[pos+1]
				if next == 0x00 || (next >= 0xd0 && next <= 0xd7) {
					pos += 2
					continue
				}
				if next == 0xff {
					pos++
					continue
				}
				break
			}
		}
	}
	return false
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

var ErrAudio = i18n.Error("file is not a valid FLAC or MP3 audio stream", "文件不是完整的 FLAC 或 MP3 音频")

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

// TryWriteFLACInPlace updates FLAC metadata blocks directly at the beginning of f
// when the existing metadata region (including PADDING blocks) can fit the new tags.
// It returns (false, false, nil) if the file must be rewritten via Write.
// If modified is true and err != nil, f has been partially or fully overwritten and
// must NOT be published as original untouched audio.
func TryWriteFLACInPlace(ctx context.Context, f io.ReadWriteSeeker, m site.Metadata, cover Cover) (written bool, modified bool, err error) {
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, false, err
	}
	r := bufio.NewReader(f)
	blocks, headerSize, err := readFLACWithSize(r)
	if err != nil {
		return false, false, err
	}
	newBlocks, err := flacTags(blocks, fields(m), cover, true)
	if err != nil {
		return false, false, err
	}
	needed := 4
	for _, block := range newBlocks {
		if len(block.data) >= 1<<24 {
			return false, false, i18n.Error("FLAC metadata block exceeds format size limit", "FLAC 标签块超过格式大小限制")
		}
		needed += 4 + len(block.data)
	}
	slack := headerSize - needed
	if slack < 0 || (slack > 0 && slack < 4) {
		return false, false, nil
	}
	for slack >= 4 {
		pad := min(slack-4, (1<<24)-1)
		if slack-4-pad > 0 && slack-4-pad < 4 {
			pad -= 4 - (slack - 4 - pad)
		}
		newBlocks = append(newBlocks, flacBlock{kind: 1, data: make([]byte, pad)})
		slack -= 4 + pad
	}
	var buf bytes.Buffer
	buf.Grow(headerSize)
	if err := writeFLAC(&buf, newBlocks); err != nil {
		return false, false, err
	}
	if buf.Len() != headerSize {
		return false, false, nil
	}
	if err := ctx.Err(); err != nil {
		return false, false, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, false, err
	}
	if _, err := f.Write(buf.Bytes()); err != nil {
		return false, true, err
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		return false, true, err
	}
	actual, err := readFLAC(bufio.NewReader(f))
	if err != nil {
		return false, true, err
	}
	if err := verifyFLACBlocks(actual, newBlocks); err != nil {
		return false, true, err
	}
	return true, true, nil
}

func verifyFLACBlocks(actual, expected []flacBlock) error {
	if len(actual) != len(expected) {
		return i18n.Error("FLAC metadata block count mismatch", "FLAC 标签块数量不一致")
	}
	for i := range actual {
		if actual[i].kind != expected[i].kind || !bytes.Equal(actual[i].data, expected[i].data) {
			return i18n.Error("FLAC metadata verification mismatch", "FLAC 标签读回与写入不一致")
		}
	}
	return nil
}

// Write copies the encoded audio unchanged, then reads back the new tags.
func Write(ctx context.Context, src io.ReadSeeker, dst io.ReadWriteSeeker, ext string, m site.Metadata, cover Cover) error {
	if _, err := src.Seek(0, io.SeekStart); err != nil {
		return err
	}
	r := bufio.NewReaderSize(src, copyBufferSize)
	bw := bufio.NewWriterSize(dst, copyBufferSize)
	list := fields(m)
	var verify func(*bufio.Reader) error
	switch ext {
	case ".flac":
		blocks, err := readFLAC(r)
		if err != nil {
			return err
		}
		blocks, err = flacTags(blocks, list, cover, false)
		if err != nil {
			return err
		}
		if err := writeFLAC(bw, blocks); err != nil {
			return err
		}
		verify = func(out *bufio.Reader) error {
			actual, err := readFLAC(out)
			if err != nil {
				return err
			}
			return verifyFLACBlocks(actual, blocks)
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
		if err := writeID3(bw, version, tags); err != nil {
			return err
		}
		verify = func(out *bufio.Reader) error {
			v, actual, err := readID3(out)
			if err != nil {
				return err
			}
			if version != v || !bytes.Equal(actual, tags) {
				return i18n.Error("ID3 metadata verification mismatch", "ID3 标签读回与写入不一致")
			}
			return nil
		}
	default:
		return ErrAudio
	}
	if _, err := io.Copy(bw, contextReader{ctx, r}); err != nil {
		return err
	}
	if err := bw.Flush(); err != nil {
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
