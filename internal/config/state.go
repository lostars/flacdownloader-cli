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
	Version       int                        `json:"version"`
	SearchHistory []string                   `json:"search_history,omitempty"`
	QueueJobs     json.RawMessage            `json:"queue_jobs,omitempty"`
	Extra         map[string]json.RawMessage `json:"-"`
}

func (s *AppState) UnmarshalJSON(data []byte) error {
	var raw map[string]json.RawMessage
	if err := json.Unmarshal(data, &raw); err != nil {
		return err
	}
	var out AppState
	for k, v := range raw {
		switch k {
		case "version":
			if err := json.Unmarshal(v, &out.Version); err != nil {
				return err
			}
		case "search_history":
			if err := json.Unmarshal(v, &out.SearchHistory); err != nil {
				return err
			}
		case "queue_jobs":
			out.QueueJobs = append(json.RawMessage(nil), v...)
		default:
			if out.Extra == nil {
				out.Extra = make(map[string]json.RawMessage)
			}
			out.Extra[k] = append(json.RawMessage(nil), v...)
		}
	}
	*s = out
	return nil
}

func (s AppState) MarshalJSON() ([]byte, error) {
	out := make(map[string]any, len(s.Extra)+3)
	for k, v := range s.Extra {
		out[k] = v
	}
	out["version"] = s.Version
	if len(s.SearchHistory) > 0 {
		out["search_history"] = s.SearchHistory
	} else {
		delete(out, "search_history")
	}
	if len(s.QueueJobs) > 0 {
		out["queue_jobs"] = s.QueueJobs
	} else {
		delete(out, "queue_jobs")
	}
	return json.Marshal(out)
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
