package metadata

import (
	"bufio"
	"bytes"
	"encoding/binary"
	"io"
	"strings"
	"unicode/utf16"

	"flacdownloader/internal/i18n"
	"flacdownloader/internal/site"
)

func syncSize(b []byte) (int, bool) {
	if len(b) != 4 || (b[0]|b[1]|b[2]|b[3])&128 != 0 {
		return 0, false
	}
	return int(b[0])<<21 | int(b[1])<<14 | int(b[2])<<7 | int(b[3]), true
}

func syncBytes(n int) []byte {
	return []byte{byte(n>>21) & 127, byte(n>>14) & 127, byte(n>>7) & 127, byte(n) & 127}
}

func readID3(r *bufio.Reader) (byte, []byte, error) {
	prefix, err := r.Peek(4)
	if err != nil {
		return 0, nil, ErrAudio
	}
	version := byte(4)
	var data []byte
	if string(prefix[:3]) == "ID3" {
		var header [10]byte
		if _, err := io.ReadFull(r, header[:]); err != nil {
			return 0, nil, ErrAudio
		}
		size, ok := syncSize(header[6:])
		if !ok || size > tagLimit || header[3] < 2 || header[3] > 4 {
			return 0, nil, ErrAudio
		}
		version = header[3]
		data = make([]byte, size)
		if _, err := io.ReadFull(r, data); err != nil {
			return 0, nil, ErrAudio
		}
		if header[3] == 4 && header[5]&16 != 0 {
			footer, err := r.Peek(10)
			if err != nil || string(footer[:3]) != "3DI" {
				return 0, nil, ErrAudio
			}
			_, _ = r.Discard(10)
		}
		if header[5] != 0 {
			version = 0 // The audio can still be validated and saved with the original tag.
		}
	}
	prefix, err = r.Peek(4)
	if err != nil || prefix[0] != 255 || prefix[1]&0xe0 != 0xe0 || prefix[1]&0x18 == 8 ||
		prefix[1]&6 != 2 || prefix[2]>>4 == 15 || prefix[2]&12 == 12 {
		return 0, nil, ErrAudio
	}
	return version, data, nil
}

func idText(version byte, values ...string) []byte {
	if version == 4 {
		return append([]byte{3}, strings.Join(values, "\x00")...)
	}
	out := []byte{1}
	for i, value := range values {
		if i > 0 {
			out = append(out, 0, 0)
		}
		out = append(out, 255, 254)
		for _, u := range utf16.Encode([]rune(value)) {
			out = binary.LittleEndian.AppendUint16(out, u)
		}
	}
	return out
}

func idFrame(w *bytes.Buffer, version byte, id string, data []byte) {
	w.WriteString(id)
	if version == 4 {
		w.Write(syncBytes(len(data)))
	} else {
		u32(w, binary.BigEndian, len(data))
	}
	w.Write([]byte{0, 0})
	w.Write(data)
}

func userTextKey(data []byte) string {
	if len(data) < 2 {
		return ""
	}
	switch data[0] {
	case 0, 3:
		key, _, _ := bytes.Cut(data[1:], []byte{0})
		return string(key)
	case 1, 2:
		var order binary.ByteOrder = binary.BigEndian
		b := data[1:]
		if len(b) >= 2 {
			switch binary.BigEndian.Uint16(b) {
			case 0xfffe:
				order = binary.LittleEndian
				b = b[2:]
			case 0xfeff:
				b = b[2:]
			}
		}
		var words []uint16
		for len(b) >= 2 {
			u := order.Uint16(b)
			if u == 0 {
				break
			}
			words = append(words, u)
			b = b[2:]
		}
		return string(utf16.Decode(words))
	default:
		return ""
	}
}

func mp3Tags(version byte, raw []byte, fields []field, m site.Metadata, cover Cover) ([]byte, error) {
	if version != 3 && version != 4 {
		return nil, i18n.Error("preserving unsupported ID3 tag version or flags", "保留原有的 ID3 标签版本或标志")
	}
	keys := make(map[string]bool, len(fields))
	var out bytes.Buffer
	for _, f := range fields {
		id := f.frame
		if id == "" {
			continue
		}
		values := f.values
		switch id {
		case "TRCK", "TPOS":
			total := m.TrackTotal
			if id == "TPOS" {
				total = m.DiscTotal
			}
			if total != "" {
				values = []string{values[0] + "/" + string(total)}
			}
		case "TDRC":
			if version == 3 {
				id = "TYER"
				year, rest, _ := strings.Cut(values[0], "-")
				if len(rest) >= 5 && rest[2] == '-' {
					idFrame(&out, version, "TDAT", idText(version, rest[3:5]+rest[:2]))
					keys["TDAT"] = true
				}
				values = []string{year}
			}
		case "TXXX":
			values = append([]string{f.key}, values...)
		default:
			if version == 3 {
				values = []string{strings.Join(values, "/")}
			}
		}
		idFrame(&out, version, id, idText(version, values...))
		key := id
		if id == "TXXX" {
			key += f.key
		}
		keys[key] = true
	}
	if len(cover.Data) != 0 {
		picture := append([]byte{0}, cover.MIME...)
		picture = append(picture, 0, 3, 0)
		picture = append(picture, cover.Data...)
		idFrame(&out, version, "APIC", picture)
	}
	for len(raw) > 0 && raw[0] != 0 {
		if len(raw) < 10 {
			return nil, i18n.Error("incomplete ID3 frame header", "ID3 帧头不完整")
		}
		id := string(raw[:4])
		n, valid := syncSize(raw[4:8])
		if version == 3 {
			size := binary.BigEndian.Uint32(raw[4:8])
			n, valid = int(size), size <= tagLimit
		}
		if !valid || n > len(raw)-10 {
			return nil, i18n.Error("invalid ID3 frame size", "ID3 帧长度无效")
		}
		data := raw[10 : 10+n]
		payload, ok := id3FramePayload(version, raw[9], data)
		key := id
		if id == "TXXX" && ok {
			key += userTextKey(payload)
		}
		drop := keys[key]
		if id == "APIC" && len(cover.Data) != 0 && ok && len(payload) > 2 {
			_, rest, found := bytes.Cut(payload[1:], []byte{0})
			drop = found && len(rest) > 0 && rest[0] == 3
		}
		if !drop {
			out.Write(raw[:10+n])
		}
		raw = raw[10+n:]
	}
	if out.Len() > tagLimit {
		return nil, i18n.Error("ID3 tag exceeds size limit", "ID3 标签超出大小限制")
	}
	return out.Bytes(), nil
}

func id3FramePayload(version, flags byte, data []byte) ([]byte, bool) {
	if flags == 0 {
		return data, true
	}
	if version != 4 || flags&(0x08|0x04) != 0 {
		return nil, false
	}
	if flags&0x40 != 0 {
		if len(data) < 1 {
			return nil, false
		}
		data = data[1:]
	}
	if flags&0x01 != 0 {
		if len(data) < 4 {
			return nil, false
		}
		data = data[4:]
	}
	if flags&0x02 != 0 {
		decoded := make([]byte, 0, len(data))
		for i := 0; i < len(data); i++ {
			decoded = append(decoded, data[i])
			if data[i] == 0xff && i+1 < len(data) && data[i+1] == 0x00 {
				i++
			}
		}
		data = decoded
	}
	return data, true
}

func writeID3(w io.Writer, version byte, data []byte) error {
	header := append([]byte{'I', 'D', '3', version, 0, 0}, syncBytes(len(data))...)
	if _, err := w.Write(header); err != nil {
		return err
	}
	_, err := w.Write(data)
	return err
}
