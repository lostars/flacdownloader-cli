package download

import (
	"bytes"
	"crypto/cipher"
	"encoding/hex"
	"testing"

	"golang.org/x/crypto/blowfish" //nolint:staticcheck // Deezer stream encryption protocol mandates Blowfish-CBC.
)

func encryptDeezerBytes(t *testing.T, plain []byte, keyHex string) []byte {
	t.Helper()
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		t.Fatal(err)
	}
	block, err := blowfish.NewCipher(key)
	if err != nil {
		t.Fatal(err)
	}
	out := make([]byte, len(plain))
	copy(out, plain)
	for chunk, off := 0, 0; off < len(out); chunk, off = chunk+1, off+deezerChunkSize {
		end := min(off+deezerChunkSize, len(out))
		if chunk%3 != 0 || end-off != deezerChunkSize {
			continue
		}
		cipher.NewCBCEncrypter(block, deezerIV[:]).CryptBlocks(out[off:end], out[off:end])
	}
	return out
}

func TestDecryptDeezerStreamChunks(t *testing.T) {
	const keyHex = "0123456789abcdef0123456789abcdef"
	// Covers: chunk 0 (encrypted), chunks 1-2 (plain), chunk 3 (encrypted),
	// chunks 4-5 (plain), and a trailing partial chunk 6 (h%3==0 but < 2048 -> plain).
	for _, size := range []int{0, 100, 2048, 2048*3 + 500, 2048*6 + 123} {
		plain := make([]byte, size)
		for i := range plain {
			plain[i] = byte((i*31 + 7) & 0xff)
		}
		enc := encryptDeezerBytes(t, plain, keyHex)
		if size >= 2048 && bytes.Equal(enc[:2048], plain[:2048]) {
			t.Fatalf("size=%d chunk 0 was not encrypted", size)
		}
		if size >= 2048*6+123 && !bytes.Equal(enc[2048*6:], plain[2048*6:]) {
			t.Fatal("trailing partial chunk on multiple-of-3 boundary should stay plaintext")
		}
		var out bytes.Buffer
		n, err := decryptDeezerStream(t.Context(), bytes.NewReader(enc), &out, keyHex)
		if err != nil || n != int64(size) || !bytes.Equal(out.Bytes(), plain) {
			t.Fatalf("size=%d decrypt mismatch: n=%d err=%v", size, n, err)
		}
	}
	for _, badKey := range []string{"", "zz", "abc", hex.EncodeToString(make([]byte, 57))} {
		if _, err := decryptDeezerStream(t.Context(), bytes.NewReader(nil), &bytes.Buffer{}, badKey); err == nil {
			t.Errorf("accepted invalid key %q", badKey)
		}
	}
}
