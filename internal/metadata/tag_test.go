package metadata

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/png"
	"io"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"flacdownloader/internal/site"
)

func imageFixture(t *testing.T) Cover {
	t.Helper()
	pixels := image.NewNRGBA(image.Rect(0, 0, 2, 2))
	pixels.Set(1, 0, color.NRGBA{R: 100, A: 255})
	var buf bytes.Buffer
	if err := png.Encode(&buf, pixels); err != nil {
		t.Fatal(err)
	}
	picture, err := ReadCover(buf.Bytes())
	if err != nil || picture.MIME != "image/png" || picture.Width != 2 || picture.Height != 2 {
		t.Fatalf("picture = %+v, err = %v", picture, err)
	}
	return picture
}

func TestAudioTags(t *testing.T) {
	for _, ext := range []string{".flac", ".mp3"} {
		t.Run(ext, func(t *testing.T) {
			src, err := os.ReadFile("testdata/silence" + ext)
			if err != nil {
				t.Fatal(err)
			}
			if got, err := Detect(bytes.NewReader(src)); got != ext || err != nil {
				t.Fatalf("detected %q, err %v", got, err)
			}
			out, err := os.Create(filepath.Join(t.TempDir(), "tagged"+ext))
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = out.Close() }()
			cover := imageFixture(t)
			tags := site.Metadata{Title: "曲名", Artists: site.Artists{"甲", "乙"}, Album: "Album", AlbumArtist: "Band",
				Date: "2026-12-04", Track: "3", TrackTotal: "12", Disc: "2", DiscTotal: "3", ISRC: "TEST123", BPM: "120.5",
				Composer: "Composer", Producer: "Producer", Source: "qobuz", SourceID: "100"}
			if err := Write(t.Context(), bytes.NewReader(src), out, ext, tags, cover); err != nil {
				t.Fatal(err)
			}
			if _, err := out.Seek(0, io.SeekStart); err != nil {
				t.Fatal(err)
			}
			before, after := bufio.NewReader(bytes.NewReader(src)), bufio.NewReader(out)
			if ext == ".flac" {
				if _, err := readFLAC(before); err != nil {
					t.Fatal(err)
				}
				blocks, err := readFLAC(after)
				if err != nil {
					t.Fatal(err)
				}
				var foundTags, foundCover bool
				for _, block := range blocks {
					switch block.kind {
					case 4:
						_, values, err := comments(block.data)
						if err != nil {
							t.Fatal(err)
						}
						for _, want := range []string{
							"TITLE=曲名", "ARTIST=甲", "ARTIST=乙", "TRACKNUMBER=3", "TRACKTOTAL=12", "DISCNUMBER=2", "DISCTOTAL=3",
							"BPM=120.5", "ALBUMARTIST=Band", "ISRC=TEST123", "SOURCE_ID=100",
						} {
							if !slices.Contains(values, want) {
								t.Errorf("missing %s in %v", want, values)
							}
						}
						if !bytes.Contains(bytes.ToUpper(block.data), []byte("CUSTOM_TAG=PRESERVED")) {
							t.Error("original custom tag was removed")
						}
						foundTags = true
					case 6:
						foundCover = bytes.HasSuffix(block.data, cover.Data)
					}
				}
				if !foundTags || !foundCover {
					t.Fatalf("FLAC tags=%v, cover=%v", foundTags, foundCover)
				}
			} else {
				if _, _, err := readID3(before); err != nil {
					t.Fatal(err)
				}
				v, raw, err := readID3(after)
				if err != nil || v != 3 {
					t.Fatalf("ID3 v%d: %v", v, err)
				}
				expected := map[string][]byte{
					"TIT2": idText(v, "曲名"), "TPE1": idText(v, "甲/乙"), "TRCK": idText(v, "3/12"), "TPOS": idText(v, "2/3"),
					"TXXX": idText(v, "SOURCE_ID", "100"), "APIC": cover.Data,
				}
				for id, value := range expected {
					if !bytes.Contains(raw, []byte(id)) || !bytes.Contains(raw, value) {
						t.Errorf("missing ID3 frame %s", id)
					}
				}
				if !bytes.Contains(raw, []byte("Preserved")) {
					t.Error("original comment was removed")
				}
			}
			oldAudio, err := io.ReadAll(before)
			if err != nil {
				t.Fatal(err)
			}
			newAudio, err := io.ReadAll(after)
			if err != nil || !bytes.Equal(oldAudio, newAudio) {
				t.Fatalf("audio frames changed, err %v", err)
			}
		})
	}
}

func TestRejectInvalidAudioAndCover(t *testing.T) {
	for _, data := range []string{"<html>login</html>", "fLaC\xff\xff\xff\xffTruncated file", "ID3\x04\x00\x00\x7f\x7f\x7f\x7f"} {
		if _, err := Detect(bytes.NewReader([]byte(data))); err == nil {
			t.Errorf("accepted %q", data)
		}
	}
	png := imageFixture(t).Data
	for _, data := range [][]byte{[]byte("text"), png[:len(png)/2]} {
		if _, err := ReadCover(data); err == nil {
			t.Errorf("accepted damaged cover of size %d", len(data))
		}
	}
}
