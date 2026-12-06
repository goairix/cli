package scaffold

import (
	"context"
	"encoding/json"
	"errors"
	"io/fs"
	"os"
	"os/exec"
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
func recoveryRecords(t *testing.T, dir string) (fileState, fileState) {
	t.Helper()
	writeFixture(t, dir, "go.mod", []byte("module test.example/recovery\n"), 0644)
	base := "schema_version: 1\ncli_version: v0.1.0\nname: recovery\nmodule: test.example/recovery\ntemplate:\n  version: v0.1.0\n  sha256: " + strings.Repeat("a", 64) + "\n  app_commit: " + strings.Repeat("b", 40) + "\ncomponents: "
	return state(base+"[http]\n", 0644), state(base+"[http, redis]\n", 0644)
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
			oldRecord, newRecord := recoveryRecords(t, dir)
			rows := []replacement{{"changed.txt", state("original", 0751), state("updated", 0751)}, {"new/file.go", fileState{}, state("new", 0644)}, {recordPath, oldRecord, newRecord}}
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
	writeFixture(t, root, "uploads/.gitignore", []byte("rules"), 0644)
	writeFixture(t, root, "uploads/photo", []byte("private"), 0600)
	writeFixture(t, root, "uploads/nested/.gitignore", []byte("private"), 0600)
	writeFixture(t, root, "scripts/hooks/test", []byte("hook"), 0755)
	r, err := os.OpenRoot(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	storageFiles, err := snapshot(t.Context(), r, nil, map[string]replacement{uploadsIgnore: {}})
	if err != nil {
		t.Fatal(err)
	}
	for file := range storageFiles {
		if strings.HasPrefix(file, "uploads/") && file != uploadsIgnore {
			t.Fatalf("unexpected upload in storage snapshot: %s", file)
		}
	}
	if _, ok := storageFiles[uploadsIgnore]; !ok {
		t.Fatal("storage placeholder missing from snapshot")
	}
	c := ChangeSet{root: root, files: map[string]replacement{recordPath: {recordPath, state("before", 0644), state("after", 0644)}}}
	c.inputs, err = snapshot(context.Background(), r, nil, c.files)
	if err != nil {
		t.Fatal(err)
	}
	verify := func(ctx context.Context, dir string) error {
		for _, private := range []string{".env", "scripts/hooks/test", ".git", "uploads"} {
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
	inputs, err := snapshot(context.Background(), r, nil, nil)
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

func TestAddRecoveryRequiresRecord(t *testing.T) {
	dir := t.TempDir()
	name := filepath.Join(dir, journalPath)
	if err := os.Mkdir(name, 0700); err != nil {
		t.Fatal(err)
	}
	err := RecoverAdd(t.Context(), dir)
	if err == nil || !strings.Contains(err.Error(), recordPath) {
		t.Fatalf("unmarked project recovery: %v", err)
	}
	if _, err := os.Stat(name); err != nil {
		t.Fatal("unmarked directory changed")
	}
}

type addProgressContext struct {
	context.Context
	check func()
}

func (c addProgressContext) Err() error { c.check(); return c.Context.Err() }

func TestAddProcessRecovery(t *testing.T) {
	if dir := os.Getenv("GOAIRIX_TEST_CRASH_PROJECT"); dir != "" {
		r, err := os.OpenRoot(dir)
		if err != nil {
			t.Fatal(err)
		}
		defer func() { _ = r.Close() }()
		before, after := recoveryRecords(t, dir)
		entries := map[string]replacement{"a.txt": {"a.txt", fileState{}, state("first", 0644)}, "b.txt": {"b.txt", fileState{}, state("second", 0600)}, recordPath: {recordPath, before, after}}
		inputs, err := snapshot(t.Context(), r, nil, entries)
		if err != nil {
			t.Fatal(err)
		}
		marker := os.Getenv("GOAIRIX_TEST_CRASH_MARKER")
		ctx := addProgressContext{t.Context(), func() {
			if _, err := r.Lstat(marker); err == nil {
				os.Exit(77)
			}
		}}
		t.Fatal("expected abrupt process exit", commitAdd(ctx, r, entries, inputs))
	}
	bin, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	for _, marker := range []string{"a.txt", "b.txt"} {
		t.Run(marker, func(t *testing.T) {
			dir := t.TempDir()
			before, _ := recoveryRecords(t, dir)
			writeFixture(t, dir, recordPath, before.Data, before.Mode)
			cmd := exec.CommandContext(t.Context(), bin, "-test.run=^TestAddProcessRecovery$")
			cmd.Env = append(os.Environ(), "GOAIRIX_TEST_CRASH_PROJECT="+dir, "GOAIRIX_TEST_CRASH_MARKER="+marker)
			out, err := cmd.CombinedOutput()
			var ex *exec.ExitError
			if !errors.As(err, &ex) || ex.ExitCode() != 77 {
				t.Fatalf("%v %s", err, out)
			}
			if err := RecoverAdd(t.Context(), dir); err != nil {
				t.Fatal(err)
			}
			for _, k := range []string{"a.txt", "b.txt", journalPath} {
				if _, err := os.Stat(filepath.Join(dir, k)); !errors.Is(err, fs.ErrNotExist) {
					t.Fatalf("transaction left %s", k)
				}
			}
			data, err := os.ReadFile(filepath.Join(dir, recordPath))
			if err != nil || string(data) != string(before.Data) {
				t.Fatal("record changed")
			}
		})
	}
}

func TestAddFinalInputCheck(t *testing.T) {
	dir := t.TempDir()
	r, err := os.OpenRoot(dir)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = r.Close() }()
	before, after := recoveryRecords(t, dir)
	writeFixture(t, dir, recordPath, before.Data, before.Mode)
	writeFixture(t, dir, "provider.go", []byte("initial"), 0600)
	inputs, err := snapshot(t.Context(), r, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	entries := map[string]replacement{"first": {"first", fileState{}, state("first", 0644)}, recordPath: {recordPath, before, after}}
	changed := false
	ctx := addProgressContext{t.Context(), func() {
		if changed {
			return
		}
		if _, err := r.Lstat("first"); err == nil {
			writeFixture(t, dir, "provider.go", []byte("concurrent edit"), 0600)
			changed = true
		}
	}}
	err = commitAdd(ctx, r, entries, inputs)
	if err == nil || !strings.Contains(err.Error(), "provider.go") {
		t.Fatalf("missed stale generation input: %v", err)
	}
	if _, err := r.Lstat("first"); !errors.Is(err, fs.ErrNotExist) {
		t.Fatal("partial write survived rollback")
	}
	record, err := readState(r, recordPath)
	if err != nil || !record.equal(before) {
		t.Fatal("updated stale record")
	}
	s, err := readState(r, "provider.go")
	if err != nil || string(s.Data) != "concurrent edit" {
		t.Fatal("concurrent edit lost")
	}
}

func TestRecoverStoragePlaceholder(t *testing.T) {
	for _, hasUpload := range []bool{false, true} {
		dir := t.TempDir()
		before, after := recoveryRecords(t, dir)
		rows := []replacement{{"uploads/.gitignore", fileState{}, state("*", 0644)}, {recordPath, before, after}}
		data, err := json.Marshal(addJournal{Format: 1, Files: rows, Dirs: []string{"uploads"}})
		if err != nil {
			t.Fatal(err)
		}
		writeFixture(t, dir, recordPath, before.Data, before.Mode)
		writeFixture(t, dir, "uploads/.gitignore", rows[0].After.Data, 0644)
		writeFixture(t, dir, journalPath+"/manifest", data, 0600)
		writeFixture(t, dir, journalPath+"/cursor", []byte("1"), 0600)
		if hasUpload {
			writeFixture(t, dir, "uploads/photo", []byte("keep"), 0600)
		}
		if err := RecoverAdd(t.Context(), dir); err != nil {
			t.Fatal(err)
		}
		if _, err := os.Stat(filepath.Join(dir, "uploads/.gitignore")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("interrupted placeholder was not rolled back")
		}
		if hasUpload {
			if got, err := os.ReadFile(filepath.Join(dir, "uploads/photo")); err != nil || string(got) != "keep" {
				t.Fatal("recovery changed an uploaded file")
			}
		} else if _, err := os.Stat(filepath.Join(dir, "uploads")); !errors.Is(err, fs.ErrNotExist) {
			t.Fatal("recovery left an empty upload directory")
		}
	}
}

func TestAddRejectsRemovalOfUserOwnedOutput(t *testing.T) {
	root, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	before, after := recoveryRecords(t, root)
	writeFixture(t, root, recordPath, before.Data, before.Mode)
	const name = "api/generated/custom.pb.go"
	const body = "package custom\n// Code generated by is mentioned in documentation.\n"
	writeFixture(t, root, name, []byte(body), 0644)
	changes, dir, err := openPlan(root)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = dir.Close() }()
	changes.files[recordPath] = replacement{recordPath, before, after}
	changes.inputs, err = snapshot(t.Context(), dir, nil, changes.files)
	if err != nil {
		t.Fatal(err)
	}
	err = applyChanges(t.Context(), root, changes, func(_ context.Context, candidate string) error {
		return os.Remove(filepath.Join(candidate, name))
	})
	if err == nil || !strings.Contains(err.Error(), name) {
		t.Fatalf("user file removal: %v", err)
	}
	for path, want := range map[string]string{name: body, recordPath: string(before.Data)} {
		got, err := os.ReadFile(filepath.Join(root, path))
		if err != nil || string(got) != want {
			t.Fatalf("changed %s after rejected removal: %v", path, err)
		}
	}
}
