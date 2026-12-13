package scaffold

import (
	"context"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"go/ast"
	"go/parser"
	"go/token"
	"io"
	"io/fs"
	"maps"
	"os"
	"path"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

type fingerprint struct {
	Digest [sha256.Size]byte
	Mode   fs.FileMode
}

const uploadsIgnore = "uploads/.gitignore"

func privateInput(name string) bool {
	if name == uploadsIgnore {
		return false
	}
	name = strings.ToLower(name)
	for _, part := range strings.Split(name, "/") {
		switch part {
		case ".git", ".hg", ".svn", ".idea", journalPath, localToolchainFile, ".env", "var", "uploads", "secrets":
			return true
		}
		if strings.HasPrefix(part, ".env.") && part != ".env.example" {
			return true
		}
	}
	switch strings.ToLower(path.Ext(name)) {
	case ".key", ".pem", ".p12", ".pfx":
		return true
	}
	return name == "scripts/hooks" || strings.HasPrefix(name, "scripts/hooks/")
}

// snapshotTree exposes only the template-owned placeholder inside the runtime upload directory.
type snapshotTree struct{ fs.FS }

func (tree snapshotTree) ReadDir(name string) ([]fs.DirEntry, error) {
	if name != "uploads" {
		return fs.ReadDir(tree.FS, name)
	}
	info, err := fs.Lstat(tree.FS, uploadsIgnore)
	if errors.Is(err, fs.ErrNotExist) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, nil
	}
	return []fs.DirEntry{fs.FileInfoToDirEntry(info)}, nil
}

// snapshot includes untracked inputs, including go:embed assets and code generators.
func snapshot(ctx context.Context, r *os.Root, dest *os.Root, planned map[string]replacement) (map[string]fingerprint, error) {
	files := map[string]fingerprint{}
	_, includeIgnore := planned[uploadsIgnore]
	err := fs.WalkDir(snapshotTree{r.FS()}, ".", func(name string, d fs.DirEntry, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		if err := ctx.Err(); err != nil {
			return err
		}
		if name == "." {
			return nil
		}
		uploadsDir := includeIgnore && name == "uploads" && d.IsDir()
		if privateInput(name) && !uploadsDir {
			if d.IsDir() {
				return fs.SkipDir
			}
			return nil
		}
		if d.IsDir() {
			if dest != nil {
				return dest.MkdirAll(name, 0755)
			}
			return nil
		}
		if d.Type()&fs.ModeSymlink != 0 {
			target, err := r.Readlink(name)
			if err != nil {
				return err
			}
			// Only reproduce links that stay inside the isolated copy.
			files[name] = fingerprint{sha256.Sum256([]byte(target)), fs.ModeSymlink}
			resolved := filepath.Clean(filepath.Join(filepath.Dir(filepath.FromSlash(name)), target))
			if dest != nil && !filepath.IsAbs(target) && filepath.IsLocal(resolved) && !privateInput(filepath.ToSlash(resolved)) {
				return dest.Symlink(target, name)
			}
			return nil
		}
		if !d.Type().IsRegular() {
			return nil
		}
		f, err := r.Open(name)
		if err != nil {
			return err
		}
		defer func() { _ = f.Close() }()
		info, err := f.Stat()
		if err != nil {
			return err
		}
		hash := sha256.New()
		var out *os.File
		var w io.Writer = hash
		if dest != nil {
			out, err = dest.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
			if err != nil {
				return err
			}
			defer func() { _ = out.Close() }()
			w = io.MultiWriter(hash, out)
		}
		if _, err = io.Copy(w, f); err != nil {
			return err
		}
		if out != nil {
			if err := out.Chmod(info.Mode().Perm()); err != nil {
				return err
			}
			if err := out.Close(); err != nil {
				return err
			}
		}
		var digest [sha256.Size]byte
		copy(digest[:], hash.Sum(nil))
		files[name] = fingerprint{digest, info.Mode().Perm()}
		return nil
	})
	return files, err
}

func sameSnapshot(before, now map[string]fingerprint) error {
	for k, v := range before {
		if now[k] != v {
			return fmt.Errorf("%s: changed since add preview; rerun add", k)
		}
	}
	for k := range now {
		if _, ok := before[k]; !ok {
			return fmt.Errorf("%s: created since add preview; rerun add", k)
		}
	}
	return nil
}

func (c ChangeSet) validateCandidate(ctx context.Context, dir string) error {
	if err := c.pack.prepare(ctx, dir, ""); err != nil {
		return err
	}
	if err := runChild(ctx, dir, "go", "build", "./..."); err != nil {
		return err
	}
	if c.apiModule {
		if err := runChild(ctx, filepath.Join(dir, "api"), "go", "test", "-mod=readonly", "./..."); err != nil {
			return err
		}
	}
	return runChild(ctx, dir, "go", "test", "./...")
}

// ApplyAdd rechecks the complete candidate input set while serializing this project's writers.
func ApplyAdd(ctx context.Context, root string, changes ChangeSet) error {
	if len(changes.modulePaths) > 0 {
		return applyChanges(ctx, root, changes, func(ctx context.Context, candidate string) error {
			// Compile production and test files without running project test binaries.
			if err := runChild(ctx, candidate, "go", "test", "-c", "-o", os.DevNull, "-mod=readonly", "./internal/..."); err != nil {
				return err
			}
			// Wire loads injectors and their dependencies under a separate build tag.
			return runChild(ctx, candidate, "go", "build", "-mod=readonly", "-tags=wireinject", "./internal/di/...")
		})
	}
	return applyChanges(ctx, root, changes, changes.validateCandidate)
}

func applyChanges(ctx context.Context, root string, c ChangeSet, validate func(context.Context, string) error) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	if canonical != c.root {
		return errors.New("add plan belongs to a different project")
	}
	return WithDirectoryLock(ctx, canonical, func(r *os.Root) error {
		if err := recoverJournal(r); err != nil {
			return err
		}
		if len(c.files) == 0 {
			return nil
		}
		// Keep relative go.mod replacements pointing at the same sibling modules.
		candidate, err := os.MkdirTemp(filepath.Dir(canonical), ".goairix-add-*")
		if err != nil {
			return err
		}
		defer func() { _ = os.RemoveAll(candidate) }()
		copyDir, err := os.OpenRoot(candidate)
		if err != nil {
			return err
		}
		defer func() { _ = copyDir.Close() }()
		copied, err := snapshot(ctx, r, copyDir, c.files)
		if err != nil {
			return err
		}
		if err := sameSnapshot(c.inputs, copied); err != nil {
			return err
		}
		for _, k := range c.Paths() {
			x := c.files[k]
			s, err := readState(copyDir, k)
			if err != nil {
				return err
			}
			if !s.equal(x.Before) {
				return fmt.Errorf("%s: changed since add preview", k)
			}
			if !x.After.Present {
				if err := copyDir.Remove(k); err != nil {
					return err
				}
				continue
			}
			if err := copyDir.MkdirAll(path.Dir(k), 0755); err != nil {
				return err
			}
			if err := copyDir.WriteFile(k, x.After.Data, x.After.Mode); err != nil {
				return err
			}
			if err := copyDir.Chmod(k, x.After.Mode); err != nil {
				return err
			}
		}
		// Only execute the generator and tool lock from the verified project pack.
		// Local tool edits remain in the project's working tree.
		if len(c.tools) > 0 {
			if err := copyDir.RemoveAll("scripts/tools"); err != nil {
				return err
			}
			for _, k := range slices.Sorted(maps.Keys(c.tools)) {
				if err := copyDir.MkdirAll(path.Dir(k), 0755); err != nil {
					return err
				}
				f := c.tools[k]
				if k == "scripts/tools/resolve.sh" {
					f.Data, err = compatibleResolver(f.Data)
					if err != nil {
						return err
					}
				}
				if err := copyDir.WriteFile(k, f.Data, f.Mode); err != nil {
					return err
				}
			}
		}
		stripGoWorkReplaces, err := stageWorkspaceGoWorkReplaces(canonical, candidate)
		if err != nil {
			return err
		}
		if err := validate(ctx, candidate); err != nil {
			return err
		}
		if err := stripGoWorkReplaces(); err != nil {
			return err
		}
		if len(c.modulePaths) > 0 {
			// A module adds source only. Keep the unmodified generation record as the
			// journal checkpoint and publish only the files advertised by the preview.
			if err := moduleAvailable(r, c.modulePaths); err != nil {
				return err
			}
			record, err := readState(copyDir, recordPath)
			if err != nil {
				return err
			}
			writes := maps.Clone(c.files)
			writes[recordPath] = replacement{recordPath, record, record}
			return commitCandidate(ctx, r, writes, copied)
		}
		candidateFiles, err := snapshot(ctx, copyDir, nil, c.files)
		if err != nil {
			return err
		}
		writes := maps.Clone(c.files)
		generated := func(k string) bool {
			return k == "go.sum" || k == "go.mod" || c.apiModule && (k == "api/go.sum" || k == "api/go.mod") ||
				path.Base(k) == "wire_gen.go" || strings.HasSuffix(k, ".pb.go")
		}
		// Buf clean can remove stale outputs after a proto rename. Journal these
		// deletions with the new outputs so the published tree matches validation.
		outputs := maps.Clone(candidateFiles)
		for k, input := range copied {
			if _, present := candidateFiles[k]; present || !input.Mode.IsRegular() {
				continue
			}
			if _, planned := writes[k]; planned || len(c.tools) > 0 && strings.HasPrefix(k, "scripts/tools/") {
				continue
			}
			if !generated(k) {
				return fmt.Errorf("%s: generation would remove a project file", k)
			}
			outputs[k] = fingerprint{}
		}
		for k, v := range outputs {
			_, plan := writes[k]
			if !plan && (!generated(k) || v == copied[k]) {
				continue
			}
			newFile, err := readState(copyDir, k)
			if err != nil {
				return err
			}
			oldFile, err := readState(r, k)
			if err != nil {
				return err
			}
			if !plan && strings.HasSuffix(k, ".go") && oldFile.Present && !generatedGoFile(k, oldFile.Data) {
				return fmt.Errorf("%s: generation would replace a user file", k)
			}
			if oldFile.Present && newFile.Present {
				newFile.Mode = oldFile.Mode
			}
			if oldFile.equal(newFile) {
				delete(writes, k)
			} else {
				writes[k] = replacement{k, oldFile, newFile}
			}
		}
		for k := range writes {
			if _, ok := candidateFiles[k]; !ok && writes[k].After.Present {
				return fmt.Errorf("%s: missing from validated candidate", k)
			}
		}
		return commitCandidate(ctx, r, writes, copied)
	})
}

func generatedGoFile(name string, data []byte) bool {
	file, err := parser.ParseFile(token.NewFileSet(), name, data, parser.PackageClauseOnly|parser.ParseComments)
	return err == nil && ast.IsGenerated(file)
}

// Reject changes to the source tree while the candidate was being validated.
func commitCandidate(ctx context.Context, r *os.Root, writes map[string]replacement, copied map[string]fingerprint) error {
	now, err := snapshot(ctx, r, nil, writes)
	if err != nil {
		return err
	}
	if err := sameSnapshot(copied, now); err != nil {
		return err
	}
	return commitAdd(ctx, r, writes, copied)
}

// RecoverAdd is called before formal planning, so a crash cannot turn a partial write into a conflict.
func RecoverAdd(ctx context.Context, root string) error {
	abs, err := filepath.Abs(root)
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(abs)
	if err != nil {
		return err
	}
	return WithDirectoryLock(ctx, root, recoverJournal)
}

type addJournal struct {
	Format int
	Files  []replacement
	Dirs   []string
}

func persist(r *os.Root, name string, b []byte, mode fs.FileMode) error {
	f, err := r.OpenFile(name, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
	if err != nil {
		return err
	}
	if _, err = f.Write(b); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	return errors.Join(err, f.Close())
}

func commitAdd(ctx context.Context, r *os.Root, writes map[string]replacement, inputs map[string]fingerprint) error {
	if len(writes) == 0 {
		return nil
	}
	keys := slices.Sorted(maps.Keys(writes))
	keys = slices.DeleteFunc(keys, func(k string) bool { return k == recordPath })
	if _, ok := writes[recordPath]; !ok {
		return errors.New("add is missing the updated project record")
	}
	keys = append(keys, recordPath)
	journal := addJournal{Format: 1}
	dirs := map[string]bool{}
	for _, k := range keys {
		journal.Files = append(journal.Files, writes[k])
		for d := path.Dir(k); d != "."; d = path.Dir(d) {
			info, err := r.Lstat(d)
			if errors.Is(err, fs.ErrNotExist) {
				dirs[d] = true
				continue
			}
			if err != nil {
				return err
			}
			if !info.IsDir() {
				return fmt.Errorf("%s: expected directory", d)
			}
			break
		}
	}
	journal.Dirs = slices.Sorted(maps.Keys(dirs))
	b, err := json.Marshal(journal)
	if err != nil {
		return err
	}
	if err := r.Mkdir(journalPath, 0700); err != nil {
		return err
	}
	j, err := r.OpenRoot(journalPath)
	if err != nil {
		return err
	}
	defer func() { _ = j.Close() }()
	if err = persist(j, "pending", b, 0600); err == nil {
		err = j.Rename("pending", "manifest")
	}
	if err == nil {
		err = SyncDirectory(j, ".")
	}
	if err == nil {
		err = SyncDirectory(r, ".")
	}
	if err != nil {
		return errors.Join(err, recoverJournal(r))
	}
	expected := maps.Clone(inputs)
	for i, x := range journal.Files {
		if err = ctx.Err(); err != nil {
			break
		}
		if x.Path == recordPath {
			now, e := snapshot(ctx, r, nil, writes)
			if e != nil {
				err = e
				break
			}
			if err = sameSnapshot(expected, now); err != nil {
				break
			}
		}
		state, e := readState(r, x.Path)
		if e != nil {
			err = e
			break
		}
		if !state.equal(x.Before) {
			err = fmt.Errorf("%s: changed during add", x.Path)
			break
		}
		if err = persist(j, "cursor.tmp", []byte(strconv.Itoa(i+1)), 0600); err != nil {
			break
		}
		if err = j.Rename("cursor.tmp", "cursor"); err != nil {
			break
		}
		if err = SyncDirectory(j, "."); err != nil {
			break
		}
		// A source-only module uses the existing record as a read-only checkpoint.
		if x.Before.equal(x.After) {
			continue
		}
		if err = replaceState(r, x.Path, x.Before, x.After); err != nil {
			break
		}
		if x.After.Present {
			expected[x.Path] = fingerprint{sha256.Sum256(x.After.Data), diskMode(x.After.Mode)}
		} else {
			delete(expected, x.Path)
		}
	}
	if err != nil {
		return errors.Join(err, recoverJournal(r))
	}
	return clearJournal(r, j)
}

func replaceState(r *os.Root, k string, expected, next fileState) error {
	state, err := readState(r, k)
	if err != nil {
		return err
	}
	if !state.equal(expected) {
		return fmt.Errorf("%s: changed during add", k)
	}
	if !next.Present {
		if err := r.Remove(k); err != nil {
			return err
		}
		return SyncDirectory(r, path.Dir(k))
	}
	if err := r.MkdirAll(path.Dir(k), 0755); err != nil {
		return err
	}
	tmp := journalPath + "/stage"
	if err := persist(r, tmp, next.Data, next.Mode); err != nil {
		return err
	}
	if !expected.Present {
		if err := r.Link(tmp, k); err != nil {
			return err
		}
		if err := r.Remove(tmp); err != nil {
			return err
		}
	} else if err := r.Rename(tmp, k); err != nil {
		return err
	}
	return SyncDirectory(r, path.Dir(k))
}

func clearJournal(r, j *os.Root) error {
	// Delete the manifest last. An interrupted cleanup can be finished on the next invocation.
	for _, name := range []string{"stage", "cursor.tmp", "cursor", "pending", "manifest"} {
		if err := j.Remove(name); err != nil && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	if err := r.Remove(journalPath); err != nil {
		return err
	}
	return SyncDirectory(r, ".")
}

func recoverJournal(r *os.Root) error {
	info, err := r.Lstat(journalPath)
	if errors.Is(err, fs.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	p, err := ReadProject(r)
	if err != nil {
		return err
	}
	if err := validateLock(p.Template); err != nil {
		return err
	}
	if !info.IsDir() {
		return fmt.Errorf("%s: expected add journal directory", journalPath)
	}
	j, err := r.OpenRoot(journalPath)
	if err != nil {
		return err
	}
	defer func() { _ = j.Close() }()
	list, err := fs.ReadDir(j.FS(), ".")
	if err != nil {
		return err
	}
	for _, f := range list {
		if !f.Type().IsRegular() || !slices.Contains([]string{"stage", "cursor.tmp", "cursor", "pending", "manifest"}, f.Name()) {
			return fmt.Errorf("%s: unrecognized file %s", journalPath, f.Name())
		}
	}
	data, err := j.ReadFile("manifest")
	if errors.Is(err, fs.ErrNotExist) {
		return clearJournal(r, j)
	}
	if err != nil {
		return err
	}
	var txn addJournal
	if json.Unmarshal(data, &txn) != nil || txn.Format != 1 || len(txn.Files) == 0 || txn.Files[len(txn.Files)-1].Path != recordPath {
		return fmt.Errorf("invalid %s manifest", journalPath)
	}
	current, err := readState(r, recordPath)
	if err != nil {
		return err
	}
	rec := txn.Files[len(txn.Files)-1]
	if !current.equal(rec.Before) && !current.equal(rec.After) {
		return fmt.Errorf("%s: project record differs from the interrupted add", recordPath)
	}
	for _, f := range txn.Files {
		if !projectFilePath(f.Path) || privateInput(f.Path) {
			return fmt.Errorf("invalid journal target %s", f.Path)
		}
	}
	hasUploadsIgnore := slices.ContainsFunc(txn.Files, func(f replacement) bool { return f.Path == uploadsIgnore })
	for _, d := range txn.Dirs {
		uploadsDir := hasUploadsIgnore && d == "uploads"
		if !projectFilePath(d) || privateInput(d) && !uploadsDir {
			return fmt.Errorf("invalid journal directory %s", d)
		}
	}
	progress, err := j.ReadFile("cursor")
	if errors.Is(err, fs.ErrNotExist) {
		return clearJournal(r, j)
	}
	if err != nil {
		return err
	}
	count, err := strconv.Atoi(string(progress))
	if err != nil || count < 0 || count > len(txn.Files) {
		return fmt.Errorf("invalid %s cursor", journalPath)
	}
	// Updating the record is the commit point. Later edits on a committed tree are independent.
	if count == len(txn.Files) {
		s, err := readState(r, recordPath)
		if err != nil {
			return err
		}
		if s.equal(txn.Files[count-1].After) {
			return clearJournal(r, j)
		}
	}
	if err := j.Remove("stage"); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return err
	}
	var conflicts []error
	for i := count - 1; i >= 0; i-- {
		x := txn.Files[i]
		s, err := readState(r, x.Path)
		if err != nil {
			conflicts = append(conflicts, err)
			continue
		}
		if s.equal(x.Before) {
			continue
		}
		if !s.equal(x.After) {
			conflicts = append(conflicts, fmt.Errorf("%s: edited after interrupted add; restore either recorded state before retrying", x.Path))
			continue
		}
		if err := replaceState(r, x.Path, x.After, x.Before); err != nil {
			return err
		}
	}
	if err := errors.Join(conflicts...); err != nil {
		return err
	}
	for _, d := range slices.Backward(txn.Dirs) {
		info, err := r.Lstat(d)
		if errors.Is(err, fs.ErrNotExist) {
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("%s: expected a journal-created directory", d)
		}
		// Remove empty directories without listing uploads that arrived during recovery.
		if err := r.Remove(d); err != nil && !errors.Is(err, fs.ErrExist) && !errors.Is(err, fs.ErrNotExist) {
			return err
		}
	}
	return clearJournal(r, j)
}
