package download

import (
	"bytes"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"testing"
)

func TestTransferRestartsWhenObjectOrValidatorChanges(t *testing.T) {
	for _, tc := range []struct {
		name, url  string
		initialTag string
		wantRange  bool
	}{
		{"new URL", "https://media.example/new", `"first"`, false},
		{"strong validation", "https://media.example/old", `"first"`, true},
		{"weak validation", "https://media.example/old", `W/"first"`, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			old, new := []byte("AAAAAAAAAA"), []byte("ZZZZZZZZZZ")
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				calls++
				if calls == 1 {
					return response(200, http.Header{"Etag": {tc.initialTag}}, old[:5], 10), nil
				}
				if (r.Header.Get("Range") != "") != tc.wantRange {
					t.Fatalf("Range header = %q", r.Header.Get("Range"))
				}
				return response(200, http.Header{"Etag": {`"second"`}}, new, 10), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			progress := func(Event) {}
			record := filepath.Join(dir, "checkpoint.json")
			if err := m.transferOnce(t.Context(), "https://media.example/old", 10, root, ".part", record, &state, progress); !errors.Is(err, errMedia) {
				t.Fatalf("short read = %v", err)
			}
			if err := m.transferOnce(t.Context(), tc.url, 10, root, ".part", record, &state, progress); err != nil {
				t.Fatal(err)
			}
			part, err := root.ReadFile(".part")
			if err != nil || !bytes.Equal(part, new) || !state.Complete {
				t.Fatalf("part = %q, err = %v, state = %+v", part, err, state)
			}
		})
	}
}

func TestTransferRejectsWrongRange(t *testing.T) {
	for _, tc := range []struct{ name, rangeHeader, etag string }{
		{"wrong offset", "bytes 3-9/10", `"same"`},
		{"wrong total", "bytes 5-10/11", `"same"`},
		{"weak response ETag", "bytes 5-9/10", `W/"same"`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			hits := 0
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				hits++
				if hits == 1 {
					return response(200, http.Header{"Etag": {`"same"`}}, []byte("12345"), 10), nil
				}
				return response(206, http.Header{"Etag": {tc.etag}, "Content-Range": {tc.rangeHeader}}, []byte("67890"), 5), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			record := filepath.Join(dir, "recover.json")
			ctx := t.Context()
			loc := "https://media.example/track"
			if err := m.transferOnce(ctx, loc, 10, root, "part", record, &state, func(Event) {}); !errors.Is(err, errMedia) {
				t.Fatal(err)
			}
			if err := m.transferOnce(ctx, loc, 10, root, "part", record, &state, func(Event) {}); !errors.Is(err, errChanged) {
				t.Fatal(err)
			}
			if _, err := root.Stat("part"); !errors.Is(err, os.ErrNotExist) || state.Complete {
				t.Fatalf("part not reset: %v %+v", err, state)
			}
		})
	}
}

func TestTransfer416RequiresProof(t *testing.T) {
	for _, valid := range []bool{false, true} {
		t.Run(fmt.Sprint(valid), func(t *testing.T) {
			hits := 0
			payload := fixture(t)
			length := int64(len(payload))
			m := testManager(t, func(r *http.Request) (*http.Response, error) {
				hits++
				header := http.Header{"Etag": {`"same"`}}
				if hits == 1 {
					return response(200, header, payload, length), nil
				}
				if r.Header.Get("Range") != fmt.Sprintf("bytes=%d-", length) {
					t.Fatal(r.Header)
				}
				header.Set("Content-Range", fmt.Sprintf("bytes */%d", length))
				if !valid {
					header.Del("Etag")
				}
				return response(416, header, nil, 0), nil
			})
			dir := t.TempDir()
			root, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = root.Close() }()
			state := checkpoint{}
			record := filepath.Join(dir, "record.json")
			loc := "https://media.example/fixture"
			if err := m.transferOnce(t.Context(), loc, length, root, "part", record, &state, func(Event) {}); err != nil {
				t.Fatal(err)
			}
			state.Complete = false
			err = m.transferOnce(t.Context(), loc, length, root, "part", record, &state, func(Event) {})
			if valid && (err != nil || !state.Complete) {
				t.Fatalf("failed valid completion: %+v %v", state, err)
			}
			if !valid && (!errors.Is(err, errChanged) || state.Complete) {
				t.Fatalf("accepted unverified completion: %+v %v", state, err)
			}
		})
	}
}
