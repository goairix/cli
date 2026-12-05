package scaffold

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"testing"
)

func state(s string, mode fs.FileMode) fileState { return fileState{true, mode, []byte(s)} }
func writeFixture(t *testing.T, root, path string, b []byte, mode fs.FileMode) {
	t.Helper()
	name := filepath.Join(root, path)
	if err := os.MkdirAll(filepath.Dir(name), 0755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(name, b, mode); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(name, mode); err != nil {
		t.Fatal(err)
	}
}
func TestAddRecovery(t *testing.T) {
	for _, tc := range []struct {
		name             string
		count            int
		human, committed bool
	}{
		{"first-file", 1, false, false}, {"before-record", 3, false, false}, {"human-edit", 2, true, false}, {"committed", 3, false, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir := t.TempDir()
			r, err := os.OpenRoot(dir)
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()
			rows := []replacement{{"changed.txt", state("original", 0751), state("updated", 0751)}, {"new/file.go", fileState{}, state("new", 0644)}, {recordPath, state("old record", 0644), state("new record", 0644)}}
			for i, row := range rows {
				s := row.Before
				if i < tc.count && (i != 2 || tc.committed) {
					s = row.After
				}
				if s.Present {
					writeFixture(t, dir, row.Path, s.Data, s.Mode)
				}
			}
			if tc.human {
				writeFixture(t, dir, "changed.txt", []byte("user owns this"), 0751)
			}
			b, err := json.Marshal(addJournal{Format: 1, Files: rows, Dirs: []string{"new"}})
			if err != nil {
				t.Fatal(err)
			}
			writeFixture(t, dir, journalPath+"/manifest", b, 0600)
			writeFixture(t, dir, journalPath+"/cursor", []byte(strconv.Itoa(tc.count)), 0600)
			err = RecoverAdd(context.Background(), dir)
			if tc.human {
				if err == nil || !strings.Contains(err.Error(), "changed.txt") {
					t.Fatalf("expected path conflict, got %v", err)
				}
				s, e := readState(r, "changed.txt")
				if e != nil || string(s.Data) != "user owns this" {
					t.Fatal("later edit overwritten")
				}
				writeFixture(t, dir, "changed.txt", rows[0].Before.Data, rows[0].Before.Mode)
				err = RecoverAdd(context.Background(), dir)
			}
			if err != nil {
				t.Fatal(err)
			}
			for _, row := range rows {
				want := row.Before
				if tc.committed {
					want = row.After
				}
				got, err := readState(r, row.Path)
				if err != nil || !got.equal(want) {
					t.Fatalf("%s: %v, %v", row.Path, got, err)
				}
			}
			if _, err := os.Stat(filepath.Join(dir, journalPath)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatal("journal was retained")
			}
			if !tc.committed {
				if _, err := os.Stat(filepath.Join(dir, "new")); !errors.Is(err, fs.ErrNotExist) {
					t.Fatal("empty directory was retained")
				}
			}
		})
	}
}

func TestAddCandidateInputChanges(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	writeFixture(t, root, "user.go", []byte("package business"), 0600)
	writeFixture(t, root, recordPath, []byte("before"), 0644)
	writeFixture(t, root, ".env", []byte("secret"), 0600)
	writeFixture(t, root, "scripts/hooks/test", []byte("hook"), 0755)
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	c := ChangeSet{root: root, files: map[string]replacement{recordPath: {recordPath, state("before", 0644), state("after", 0644)}}}
	c.inputs, err = snapshot(context.Background(), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(ctx context.Context, dir string) error {
		for _, private := range []string{".env", "scripts/hooks/test", ".git"} {
			if _, err := os.Stat(filepath.Join(dir, private)); !errors.Is(err, fs.ErrNotExist) {
				t.Fatalf("candidate contains %s", private)
			}
		}
		data, err := os.ReadFile(filepath.Join(dir, "user.go"))
		if err != nil || string(data) != "package business" {
			t.Fatal("missing unstaged build input")
		}
		writeFixture(t, root, "user.go", []byte("package modified"), 0600)
		return nil
	}
	if err := applyChanges(context.Background(), root, c, verify); err == nil || !strings.Contains(err.Error(), "user.go") {
		t.Fatalf("stale input accepted: %v", err)
	}
	s, err := readState(r, recordPath)
	if err != nil || string(s.Data) != "before" {
		t.Fatal("record changed")
	}
}

func TestConcurrentAddRechecksPlan(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	writeFixture(t, root, recordPath, []byte("initial"), 0644)
	inputs, err := snapshot(context.Background(), r, nil)
	if err != nil {
		t.Fatal(err)
	}
	ch := make(chan error, 2)
	for _, component := range []string{"first", "second"} {
		go func() {
			c := ChangeSet{root: root, inputs: inputs, files: map[string]replacement{recordPath: {recordPath, state("initial", 0644), state(component, 0644)}, component: {component, fileState{}, state(component, 0644)}}}
			ch <- applyChanges(context.Background(), root, c, func(ctx context.Context, _ string) error { return ctx.Err() })
		}()
	}
	first, second := <-ch, <-ch
	if (first == nil) == (second == nil) {
		t.Fatalf("expected exactly one successful apply: %v, %v", first, second)
	}
	s, err := readState(r, recordPath)
	if err != nil || !slices.Contains([]string{"first", "second"}, string(s.Data)) {
		t.Fatal("incorrect record")
	}
	for _, name := range []string{"first", "second"} {
		s2, err := readState(r, name)
		if err != nil || s2.Present != (string(s.Data) == name) {
			t.Fatal("inconsistent project state")
		}
	}
}
