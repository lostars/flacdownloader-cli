package download

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"time"

	"flacdownloader/internal/config"
	"flacdownloader/internal/i18n"
)

const DefaultStaleCheckpointAge = 30 * 24 * time.Hour

func acquireTaskLock(lockPath string) (*os.File, error) {
	for range 4 {
		lf, err := os.OpenFile(lockPath, os.O_CREATE|os.O_RDWR, 0600)
		if err != nil {
			return nil, err
		}
		if err := lock(lf); err != nil {
			_ = lf.Close()
			return nil, err
		}
		if verifyLockInode(lf, lockPath) {
			return lf, nil
		}
		_ = lf.Close()
	}
	return nil, i18n.Error("this download task is already running in another process", "这个下载任务正在另一个进程中处理")
}

func taskKeyHash(output, dir string, task Task) string {
	albumID := ""
	if task.Album != nil {
		albumID = string(task.Album.ID)
	}
	identity := strings.Join([]string{
		output, dir,
		string(task.Track.Source), string(task.Track.ID), string(task.Format.ID), albumID,
	}, "\x00")
	digest := sha256.Sum256([]byte(identity))
	return hex.EncodeToString(digest[:16])
}

// CleanupTasksTempFiles removes temporary partial files (.flacdownloader-*.part)
// and checkpoint/lock files for the given unfinished tasks, leaving any already
// published user audio files completely untouched.
func CleanupTasksTempFiles(stateDir, outputDir string, cfg config.Config, tasks []Task) {
	if len(tasks) == 0 {
		return
	}
	var output string
	if strings.TrimSpace(outputDir) != "" {
		if expanded, err := config.ExpandPath(outputDir); err == nil {
			if abs, err := filepath.Abs(expanded); err == nil {
				if resolved, err := filepath.EvalSymlinks(abs); err == nil {
					output = resolved
				} else {
					output = abs
				}
			}
		}
	}
	dlStateDir := ""
	if strings.TrimSpace(stateDir) != "" {
		dlStateDir = filepath.Join(stateDir, "downloads")
	}

	var root *os.Root
	if output != "" {
		if r, err := os.OpenRoot(output); err == nil {
			root = r
			defer func() { _ = root.Close() }()
		}
	}

	for _, task := range tasks {
		if task.Track.ID == "" {
			continue
		}
		dir := "."
		if task.Album != nil {
			dir = filepath.Dir(targetNameWithTemplates(task, "", task.Format.Extension(), cfg.TrackTemplate, cfg.AlbumTemplate))
		}
		key := taskKeyHash(output, dir, task)
		if dlStateDir != "" {
			lockPath := filepath.Join(dlStateDir, key+".lock")
			statePath := filepath.Join(dlStateDir, key+".json")
			if err := os.MkdirAll(dlStateDir, 0700); err != nil {
				continue
			}
			lf, err := acquireTaskLock(lockPath)
			if err != nil {
				// Another process holds the lock (or lock dir inaccessible); skip touching its files.
				continue
			}
			_ = os.Remove(statePath)
			if root != nil {
				_ = root.Remove(filepath.Join(dir, ".flacdownloader-"+key+".part"))
			}
			removeLockedFile(lf, lockPath)
			continue
		}
		if root != nil {
			_ = root.Remove(filepath.Join(dir, ".flacdownloader-"+key+".part"))
		}
	}
}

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
		lf, err := acquireTaskLock(lockPath)
		if err != nil {
			continue
		}
		if isJSON {
			jsonPath := filepath.Join(dir, name)
			if state, readErr := readCheckpoint(jsonPath); readErr == nil {
				removeStalePart(key, state)
			}
			if err := os.Remove(jsonPath); err == nil {
				removed++
			}
		} else {
			removed++
		}
		removeLockedFile(lf, lockPath)
	}
	return removed, nil
}

func removeStalePart(key string, state checkpoint) {
	outDir := strings.TrimSpace(state.OutputDir)
	partRel := filepath.Clean(strings.TrimSpace(state.PartRel))
	if outDir == "" || partRel == "" || partRel == "." || filepath.IsAbs(partRel) {
		return
	}
	if filepath.Base(partRel) != ".flacdownloader-"+key+".part" {
		return
	}
	root, err := os.OpenRoot(outDir)
	if err != nil {
		return
	}
	defer func() { _ = root.Close() }()
	_ = root.Remove(partRel)
}
