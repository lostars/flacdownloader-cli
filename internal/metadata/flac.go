package metadata

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"strings"

	"flacdownloader/internal/i18n"
)

type flacBlock struct {
	kind byte
	data []byte
}

const tagLimit = 32 << 20

func readFLAC(r *bufio.Reader) ([]flacBlock, error) {
	blocks, _, err := readFLACWithSize(r)
	return blocks, err
}

func readFLACWithSize(r *bufio.Reader) ([]flacBlock, int, error) {
	header, err := r.Peek(4)
	if err != nil || string(header) != "fLaC" {
		return nil, 0, ErrAudio
	}
	_, _ = r.Discard(4)
	var blocks []flacBlock
	total := 0
	for {
		var h [4]byte
		if _, err := io.ReadFull(r, h[:]); err != nil {
			return nil, 0, ErrAudio
		}
		kind, length := h[0]&127, int(h[1])<<16|int(h[2])<<8|int(h[3])
		total += length + 4
		if total > tagLimit || len(blocks) >= 512 || kind == 127 ||
			(len(blocks) == 0 && (kind != 0 || length != 34)) || (len(blocks) > 0 && kind == 0) {
			return nil, 0, ErrAudio
		}
		block := flacBlock{kind, make([]byte, length)}
		if _, err := io.ReadFull(r, block.data); err != nil {
			return nil, 0, ErrAudio
		}
		blocks = append(blocks, block)
		if h[0]&128 != 0 {
			break
		}
	}
	frame, err := r.Peek(6)
	if err != nil || frame[0] != 255 || frame[1]&0xfe != 0xf8 || frame[2]>>4 == 0 || frame[3]&1 != 0 {
		return nil, 0, ErrAudio
	}
	return blocks, 4 + total, nil
}

func comments(data []byte) (string, []string, error) {
	if len(data) < 8 {
		return "", nil, i18n.Error("invalid Vorbis Comment", "无效的 Vorbis Comment")
	}
	r := bytes.NewReader(data)
	read := func() (string, bool) {
		var n uint32
		if binary.Read(r, binary.LittleEndian, &n) != nil || int64(n) > int64(r.Len()) {
			return "", false
		}
		b := make([]byte, n)
		_, _ = io.ReadFull(r, b)
		return string(b), true
	}
	vendor, ok := read()
	var count uint32
	if !ok || binary.Read(r, binary.LittleEndian, &count) != nil || count > 65536 || int64(count)*4 > int64(r.Len()) {
		return "", nil, i18n.Error("invalid Vorbis Comment", "无效的 Vorbis Comment")
	}
	out := make([]string, 0, count)
	for range count {
		v, ok := read()
		if !ok {
			return "", nil, i18n.Error("invalid Vorbis Comment", "无效的 Vorbis Comment")
		}
		out = append(out, v)
	}
	return vendor, out, nil
}

func u32(buf *bytes.Buffer, order binary.ByteOrder, n int) {
	var data [4]byte
	order.PutUint32(data[:], uint32(n))
	_, _ = buf.Write(data[:])
}

func flacTags(blocks []flacBlock, fields []field, cover Cover, dropPadding bool) ([]flacBlock, error) {
	keys := make(map[string]bool, len(fields))
	var tags []string
	for _, f := range fields {
		keys[f.key] = true
		for _, v := range f.values {
			tags = append(tags, f.key+"="+v)
		}
	}
	vendor := "flacdownloader"
	out := make([]flacBlock, 0, len(blocks)+2)
	for _, block := range blocks {
		switch block.kind {
		case 1:
			if !dropPadding {
				out = append(out, block)
			}
		case 4:
			oldVendor, oldTags, err := comments(block.data)
			if err != nil {
				return nil, err
			}
			if oldVendor != "" {
				vendor = oldVendor
			}
			for _, value := range oldTags {
				key, _, _ := strings.Cut(value, "=")
				if !keys[strings.ToUpper(key)] {
					tags = append(tags, value)
				}
			}
		case 6:
			if len(cover.Data) == 0 || len(block.data) < 4 || binary.BigEndian.Uint32(block.data[:4]) != 3 {
				out = append(out, block)
			}
		default:
			out = append(out, block)
		}
	}
	var b bytes.Buffer
	le, be := binary.LittleEndian, binary.BigEndian
	u32(&b, le, len(vendor))
	b.WriteString(vendor)
	u32(&b, le, len(tags))
	for _, tag := range tags {
		u32(&b, le, len(tag))
		b.WriteString(tag)
	}
	out = append(out, flacBlock{4, bytes.Clone(b.Bytes())})
	if len(cover.Data) != 0 {
		b.Reset()
		u32(&b, be, 3)
		u32(&b, be, len(cover.MIME))
		b.WriteString(cover.MIME)
		for _, n := range []int{0, cover.Width, cover.Height, cover.Depth, 0, len(cover.Data)} {
			u32(&b, be, n)
		}
		b.Write(cover.Data)
		out = append(out, flacBlock{6, b.Bytes()})
	}
	return out, nil
}

func writeFLAC(w io.Writer, blocks []flacBlock) error {
	if _, err := io.WriteString(w, "fLaC"); err != nil {
		return err
	}
	for i, block := range blocks {
		n := len(block.data)
		if n >= 1<<24 {
			return i18n.Error("FLAC metadata block exceeds format size limit", "FLAC 标签块超过格式大小限制")
		}
		h := [4]byte{block.kind, byte(n >> 16), byte(n >> 8), byte(n)}
		if i == len(blocks)-1 {
			h[0] |= 128
		}
		if _, err := w.Write(h[:]); err != nil {
			return err
		}
		if _, err := w.Write(block.data); err != nil {
			return err
		}
	}
	return nil
}
