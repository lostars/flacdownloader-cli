package config

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strings"
	"sync"
)

const (
	AppStateVersion  = 1
	MaxSearchHistory = 20
	stateLimit       = 8 << 20
)

// AppState stores extensible client-side persistent state (such as search
// history and download queue jobs) as a versioned JSON object so future
// persisted fields can be added as top-level keys without breaking existing files.
type AppState struct {
	Version       int             `json:"version"`
	SearchHistory []string        `json:"search_history,omitempty"`
	QueueJobs     json.RawMessage `json:"queue_jobs,omitempty"`
}

var stateMu sync.Mutex

func (p Paths) StateFile() string {
	if p.State == "" {
		return ""
	}
	return filepath.Join(p.State, "state.json")
}

func NormalizeSearchHistory(items []string) []string {
	out := make([]string, 0, min(len(items), MaxSearchHistory))
	seen := make(map[string]struct{}, min(len(items), MaxSearchHistory))
	for _, raw := range items {
		q := strings.TrimSpace(raw)
		if q == "" {
			continue
		}
		if _, dup := seen[q]; dup {
			continue
		}
		seen[q] = struct{}{}
		out = append(out, q)
		if len(out) >= MaxSearchHistory {
			break
		}
	}
	return out
}

func LoadState(path string) (AppState, error) {
	state := AppState{Version: AppStateVersion}
	if strings.TrimSpace(path) == "" {
		return state, nil
	}
	file, err := os.Open(path)
	if errors.Is(err, os.ErrNotExist) {
		return state, nil
	}
	if err != nil {
		return state, err
	}
	defer func() { _ = file.Close() }()
	if err := json.NewDecoder(io.LimitReader(file, stateLimit)).Decode(&state); err != nil {
		return AppState{Version: AppStateVersion}, err
	}
	if state.Version <= 0 {
		state.Version = AppStateVersion
	}
	state.SearchHistory = NormalizeSearchHistory(state.SearchHistory)
	return state, nil
}

func SaveState(path string, state AppState) error {
	if strings.TrimSpace(path) == "" {
		return nil
	}
	if state.Version <= 0 {
		state.Version = AppStateVersion
	}
	state.SearchHistory = NormalizeSearchHistory(state.SearchHistory)
	data, err := json.MarshalIndent(state, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	stateMu.Lock()
	defer stateMu.Unlock()
	return writePrivate(path, func(w io.Writer) error {
		_, err := w.Write(data)
		return err
	})
}
