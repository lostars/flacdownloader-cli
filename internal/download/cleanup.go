package download

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const DefaultStaleCheckpointAge = 30 * 24 * time.Hour

// CleanStaleCheckpoints removes abandoned download checkpoint (.json) and lock
// (.lock) files older than maxAge from <stateDir>/downloads, skipping any task
// currently locked by an active download process.
func CleanStaleCheckpoints(stateDir string, maxAge time.Duration) (int, error) {
	if strings.TrimSpace(stateDir) == "" || maxAge <= 0 {
		return 0, nil
	}
	dir := filepath.Join(stateDir, "downloads")
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	cutoff := time.Now().Add(-maxAge)
	hasJSON := make(map[string]bool)
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		if key, ok := strings.CutSuffix(entry.Name(), ".json"); ok {
			hasJSON[key] = true
		}
	}
	removed := 0
	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}
		name := entry.Name()
		var key string
		isJSON := false
		if k, ok := strings.CutSuffix(name, ".json"); ok {
			key, isJSON = k, true
		} else if k, ok := strings.CutSuffix(name, ".lock"); ok && !hasJSON[k] {
			key = k
		} else {
			continue
		}
		info, err := entry.Info()
		if err != nil || info.ModTime().After(cutoff) {
			continue
		}
		lockPath := filepath.Join(dir, key+".lock")
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			continue
		}
		if err := lock(lf); err != nil {
			_ = lf.Close()
			continue
		}
		if isJSON {
			if err := os.Remove(filepath.Join(dir, name)); err == nil {
				removed++
			}
		} else {
			removed++
		}
		_ = lf.Close()
		_ = os.Remove(lockPath)
	}
	return removed, nil
}
