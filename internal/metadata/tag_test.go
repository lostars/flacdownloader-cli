package metadata

import (
	"bufio"
	"bytes"
	"image"
	"image/color"
	"image/jpeg"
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
	corruptCRC := bytes.Clone(png)
	corruptCRC[len(corruptCRC)-1] ^= 0xff

	pixels := image.NewNRGBA(image.Rect(0, 0, 4, 4))
	var jpegBuf bytes.Buffer
	if err := jpeg.Encode(&jpegBuf, pixels, nil); err != nil {
		t.Fatal(err)
	}
	validJPEG := jpegBuf.Bytes()
	if cover, err := ReadCover(validJPEG); err != nil || cover.MIME != "image/jpeg" || cover.Width != 4 || cover.Height != 4 {
		t.Fatalf("valid jpeg rejected: %+v, %v", cover, err)
	}

	for _, data := range [][]byte{[]byte("text"), png[:len(png)/2], corruptCRC, validJPEG[:len(validJPEG)/2]} {
		if _, err := ReadCover(data); err == nil {
			t.Errorf("accepted damaged cover of size %d", len(data))
		}
	}
}

func TestTryWriteFLACInPlace(t *testing.T) {
	src, err := os.ReadFile("testdata/silence.flac")
	if err != nil {
		t.Fatal(err)
	}
	beforeReader := bufio.NewReader(bytes.NewReader(src))
	origBlocks, err := readFLAC(beforeReader)
	if err != nil {
		t.Fatal(err)
	}
	origAudio, err := io.ReadAll(beforeReader)
	if err != nil {
		t.Fatal(err)
	}

	// Build a FLAC file with a generous PADDING block so in-place update fits.
	paddedBlocks := append(slices.Clone(origBlocks), flacBlock{kind: 1, data: make([]byte, 4096)})
	var padded bytes.Buffer
	if err := writeFLAC(&padded, paddedBlocks); err != nil {
		t.Fatal(err)
	}
	padded.Write(origAudio)

	path := filepath.Join(t.TempDir(), "inplace.flac")
	if err := os.WriteFile(path, padded.Bytes(), 0600); err != nil {
		t.Fatal(err)
	}
	f, err := os.OpenFile(path, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = f.Close() }()

	cover := imageFixture(t)
	tags := site.Metadata{Title: "原地写入", Artist: "艺人", Album: "专辑"}
	ok, modified, err := TryWriteFLACInPlace(t.Context(), f, tags, cover)
	if err != nil || !ok || !modified {
		t.Fatalf("in-place write = (%v, %v, %v), want (true, true, nil)", ok, modified, err)
	}
	if _, err := f.Seek(0, io.SeekStart); err != nil {
		t.Fatal(err)
	}
	afterReader := bufio.NewReader(f)
	blocks, err := readFLAC(afterReader)
	if err != nil {
		t.Fatal(err)
	}
	afterAudio, err := io.ReadAll(afterReader)
	if err != nil || !bytes.Equal(origAudio, afterAudio) {
		t.Fatalf("audio frames modified by in-place write, err = %v", err)
	}
	var foundTitle, foundCover bool
	for _, b := range blocks {
		if b.kind == 4 && bytes.Contains(b.data, []byte("TITLE=原地写入")) {
			foundTitle = true
		}
		if b.kind == 6 && bytes.HasSuffix(b.data, cover.Data) {
			foundCover = true
		}
	}
	if !foundTitle || !foundCover {
		t.Fatalf("in-place tags missing: title=%v cover=%v", foundTitle, foundCover)
	}

	// Without enough room (huge cover), TryWriteFLACInPlace cleanly reports ok=false.
	tightPath := filepath.Join(t.TempDir(), "tight.flac")
	if err := os.WriteFile(tightPath, src, 0600); err != nil {
		t.Fatal(err)
	}
	tightFile, err := os.OpenFile(tightPath, os.O_RDWR, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = tightFile.Close() }()
	ok, modified, err = TryWriteFLACInPlace(t.Context(), tightFile, tags, Cover{Data: make([]byte, 8192), MIME: "image/png", Width: 2, Height: 2, Depth: 24})
	if err != nil || ok || modified {
		t.Fatalf("oversized in-place write = (%v, %v, %v), want (false, false, nil)", ok, modified, err)
	}
}

type corruptOnVerifyRWS struct {
	data    []byte
	pos     int64
	written bool
}

func (c *corruptOnVerifyRWS) Read(p []byte) (int, error) {
	if c.pos >= int64(len(c.data)) {
		return 0, io.EOF
	}
	n := copy(p, c.data[c.pos:])
	c.pos += int64(n)
	return n, nil
}

func (c *corruptOnVerifyRWS) Write(p []byte) (int, error) {
	c.written = true
	// Corrupt the header during write to simulate read-back verification failure after modification.
	end := c.pos + int64(len(p))
	if end > int64(len(c.data)) {
		c.data = append(c.data, make([]byte, end-int64(len(c.data)))...)
	}
	copy(c.data[c.pos:], p)
	if len(c.data) >= 4 {
		c.data[0] = 'X'
	}
	c.pos = end
	return len(p), nil
}

func (c *corruptOnVerifyRWS) Seek(offset int64, whence int) (int64, error) {
	var next int64
	switch whence {
	case io.SeekStart:
		next = offset
	case io.SeekCurrent:
		next = c.pos + offset
	case io.SeekEnd:
		next = int64(len(c.data)) + offset
	}
	c.pos = next
	return next, nil
}

func TestTryWriteFLACInPlaceReportsModifiedOnVerifyFailure(t *testing.T) {
	src, err := os.ReadFile(filepath.Join("testdata", "silence.flac"))
	if err != nil {
		t.Fatal(err)
	}
	r := bufio.NewReader(bytes.NewReader(src))
	origBlocks, err := readFLAC(r)
	if err != nil {
		t.Fatal(err)
	}
	origAudio, err := io.ReadAll(r)
	if err != nil {
		t.Fatal(err)
	}
	var padded bytes.Buffer
	paddedBlocks := append(slices.Clone(origBlocks), flacBlock{kind: 1, data: make([]byte, 4096)})
	if err := writeFLAC(&padded, paddedBlocks); err != nil {
		t.Fatal(err)
	}
	padded.Write(origAudio)

	rws := &corruptOnVerifyRWS{data: padded.Bytes()}
	ok, modified, err := TryWriteFLACInPlace(t.Context(), rws, site.Metadata{Title: "bad"}, Cover{})
	if err == nil || ok || !modified {
		t.Fatalf("corrupted in-place write = (%v, %v, %v), want (false, true, non-nil)", ok, modified, err)
	}
}

func TestMergeID3v24DedupsAPICAndTXXXWithDataLengthIndicator(t *testing.T) {
	// Build an ID3v2.4 APIC (type 3) frame and TXXX (BARCODE) frame with format flag 0x01 (Data Length Indicator).
	var raw bytes.Buffer
	writeV24Flagged := func(id string, flags byte, body []byte) {
		raw.WriteString(id)
		raw.Write(syncBytes(len(body)))
		raw.Write([]byte{0, flags})
		raw.Write(body)
	}
	apicBody := append([]byte{0}, []byte("image/jpeg")...)
	apicBody = append(apicBody, 0, 3, 0, 1, 2, 3)
	writeV24Flagged("APIC", 0x01, append(syncBytes(len(apicBody)), apicBody...))

	txxxBody := append([]byte{3}, []byte("BARCODE")...)
	txxxBody = append(txxxBody, 0)
	txxxBody = append(txxxBody, []byte("old-upc")...)
	writeV24Flagged("TXXX", 0x01, append(syncBytes(len(txxxBody)), txxxBody...))

	meta := site.Metadata{Barcode: "new-upc"}
	merged, err := mp3Tags(4, raw.Bytes(), fields(meta), meta, Cover{MIME: "image/jpeg", Data: []byte{9, 8, 7}})
	if err != nil {
		t.Fatalf("mp3Tags failed: %v", err)
	}
	if count := bytes.Count(merged, []byte("APIC")); count != 1 {
		t.Fatalf("expected exactly 1 APIC frame after deduping ID3v2.4 DLI frame, got %d", count)
	}
	if bytes.Contains(merged, []byte("old-upc")) || !bytes.Contains(merged, []byte("new-upc")) {
		t.Fatalf("expected old TXXX BARCODE replaced with new-upc")
	}
}
