package download

import (
	"bufio"
	"context"
	"crypto/cipher"
	"encoding/hex"
	"errors"
	"io"
	"os"

	"golang.org/x/crypto/blowfish" //nolint:staticcheck // Deezer stream encryption protocol mandates Blowfish-CBC.

	"flacdownloader/internal/i18n"
)

const deezerChunkSize = 2048

var deezerIV = [8]byte{0, 1, 2, 3, 4, 5, 6, 7}

// decryptDeezerStream decrypts a Deezer Blowfish-CBC stream in 2048-byte chunks,
// matching flacdownloader.com's client-side decryptor (every 3rd full 2048-byte chunk).
func decryptDeezerStream(ctx context.Context, src io.Reader, dst io.Writer, keyHex string) (int64, error) {
	key, err := hex.DecodeString(keyHex)
	if err != nil {
		return 0, i18n.Error("invalid Deezer decryption key", "无效的 Deezer 解密密钥")
	}
	block, err := blowfish.NewCipher(key)
	if err != nil {
		return 0, i18n.Error("invalid Deezer decryption key", "无效的 Deezer 解密密钥")
	}
	var buf [deezerChunkSize]byte
	var total int64
	for chunk := 0; ; chunk++ {
		if err := ctx.Err(); err != nil {
			return total, err
		}
		n, readErr := io.ReadFull(src, buf[:])
		if n > 0 {
			if chunk%3 == 0 && n == deezerChunkSize {
				cipher.NewCBCDecrypter(block, deezerIV[:]).CryptBlocks(buf[:n], buf[:n])
			}
			written, writeErr := dst.Write(buf[:n])
			total += int64(written)
			if writeErr != nil {
				return total, writeErr
			}
		}
		if errors.Is(readErr, io.EOF) || errors.Is(readErr, io.ErrUnexpectedEOF) {
			return total, nil
		}
		if readErr != nil {
			return total, readErr
		}
	}
}

func decryptDeezerPart(ctx context.Context, root *os.Root, part, dstPath, keyHex string) error {
	src, err := root.Open(part)
	if err != nil {
		return err
	}
	defer func() { _ = src.Close() }()
	dst, err := root.OpenFile(dstPath, os.O_EXCL|os.O_CREATE|os.O_RDWR, 0600)
	if err != nil {
		return err
	}
	const ioBufSize = 256 << 10
	br := bufio.NewReaderSize(src, ioBufSize)
	bw := bufio.NewWriterSize(dst, ioBufSize)
	_, decErr := decryptDeezerStream(ctx, br, bw, keyHex)
	if decErr == nil {
		decErr = bw.Flush()
	}
	if closeErr := dst.Close(); decErr == nil {
		decErr = closeErr
	}
	if decErr != nil {
		_ = root.Remove(dstPath)
	}
	return decErr
}
