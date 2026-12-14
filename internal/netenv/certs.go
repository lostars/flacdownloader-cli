package netenv

import (
	"os"
	"path/filepath"
	"strings"
)

const (
	termuxDefaultCertFile = "/data/data/com.termux/files/usr/etc/tls/cert.pem"
	androidAPEXCertDir    = "/apex/com.android.conscrypt/cacerts"
	androidSystemCertDir  = "/system/etc/security/cacerts"
	androidUserCertDir    = "/data/misc/keychain/certs-added"
)

type certEnv struct {
	key   string
	value string
}

// resolveAndroidCerts picks the CA bundle file or directory environment override
// for static CGO_ENABLED=0 GOOS=linux binaries running in Termux or Android shell.
// Returns a zero certEnv if the user already configured SSL_CERT_FILE/SSL_CERT_DIR
// or if no Android/Termux certificate store is found.
func resolveAndroidCerts(
	isAndroid bool,
	getenv func(string) string,
	readableFile func(string) bool,
	nonEmptyDir func(string) bool,
) certEnv {
	if getenv("SSL_CERT_FILE") != "" || getenv("SSL_CERT_DIR") != "" {
		return certEnv{}
	}

	// 1. Prefer Termux's up-to-date CA bundle when running in Termux or Android.
	var certFiles []string
	if prefix := getenv("PREFIX"); prefix != "" &&
		(isAndroid || getenv("TERMUX_VERSION") != "" || strings.Contains(prefix, "com.termux")) {
		certFiles = append(certFiles, filepath.Join(prefix, "etc", "tls", "cert.pem"))
	}
	if len(certFiles) == 0 || certFiles[0] != termuxDefaultCertFile {
		certFiles = append(certFiles, termuxDefaultCertFile)
	}
	for _, f := range certFiles {
		if readableFile(f) {
			return certEnv{key: "SSL_CERT_FILE", value: f}
		}
	}

	// 2. Fallback to Android system roots (Android 14+ Conscrypt APEX first, then
	// legacy /system) plus user-added CA certificates if present.
	var dirs []string
	for _, dir := range []string{androidAPEXCertDir, androidSystemCertDir} {
		if nonEmptyDir(dir) {
			dirs = append(dirs, dir)
			break
		}
	}
	if len(dirs) > 0 && nonEmptyDir(androidUserCertDir) {
		dirs = append(dirs, androidUserCertDir)
	}
	if len(dirs) > 0 {
		return certEnv{key: "SSL_CERT_DIR", value: strings.Join(dirs, string(os.PathListSeparator))}
	}
	return certEnv{}
}

func isReadableFile(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	info, err := f.Stat()
	return err == nil && !info.IsDir() && info.Size() > 0
}

func isNonEmptyReadableDir(path string) bool {
	f, err := os.Open(path)
	if err != nil {
		return false
	}
	defer f.Close()
	entries, err := f.ReadDir(1)
	return err == nil && len(entries) > 0
}
