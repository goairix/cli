// Command templatepack produces the same immutable asset used by goairix new.
package main

import (
	"bytes"
	"flag"
	"fmt"
	"os"
	"path/filepath"

	"github.com/goairix/cli/internal/scaffold"
)

func main() {
	out := flag.String("o", "goairix-templates.zip", "path to the release asset")
	tag := flag.String("tag", "", "require this release tag to match the embedded manifest")
	flag.Parse()
	if err := run(*out, *tag); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(out, tag string) error {
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	if tag != "" && (tag != pack.Version || tag != scaffold.Version) {
		return fmt.Errorf("tag %s disagrees with template %s or CLI %s", tag, pack.Version, scaffold.Version)
	}
	var asset bytes.Buffer
	if err = scaffold.WritePack(&asset, pack.FS); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(out), ".templatepack-*")
	if err != nil {
		return err
	}
	defer func() { _ = os.Remove(f.Name()) }()
	if _, err = f.Write(asset.Bytes()); err != nil {
		_ = f.Close()
		return err
	}
	if err = f.Close(); err != nil {
		return err
	}
	if err = os.Link(f.Name(), out); os.IsExist(err) {
		info, err := os.Lstat(out)
		if err != nil {
			return err
		}
		if !info.Mode().IsRegular() || info.Size() != int64(asset.Len()) {
			return fmt.Errorf("existing file %s differs from release pack", out)
		}
		old, err := os.ReadFile(out)
		if err != nil {
			return err
		}
		if !bytes.Equal(old, asset.Bytes()) {
			return fmt.Errorf("existing file %s differs from release pack", out)
		}
	} else if err != nil {
		return err
	}
	fmt.Printf("%s  %s\n", pack.Lock.SHA256, out)
	return nil
}
