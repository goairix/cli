package stack

import (
	"bytes"
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"io/fs"
	"os"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/scaffold"
)

func syncDirectory(r *os.Root, path string) error {
	f, err := r.Open(path)
	if err != nil {
		return err
	}
	return errors.Join(f.Sync(), f.Close())
}

// replaceFile syncs contents before rename and the directory afterwards.
func replaceFile(r *os.Root, path string, expected, data []byte, mode fs.FileMode) error {
	tmp := ".goairix-write-" + rand.Text()
	f, err := r.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
	if err != nil {
		return err
	}
	defer func() { _ = r.Remove(tmp) }()
	if _, err = f.Write(data); err == nil {
		err = f.Chmod(mode)
	}
	if err == nil {
		err = f.Sync()
	}
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if expected == nil {
		if err = r.Link(tmp, path); err != nil {
			return err
		}
	} else {
		current, err := regularFile(r, path)
		if err != nil {
			return err
		}
		if !bytes.Equal(current, expected) {
			return fmt.Errorf("%s changed during operation", path)
		}
		if err = r.Rename(tmp, path); err != nil {
			return err
		}
	}
	return syncDirectory(r, ".")
}

func regularFile(r *os.Root, path string) ([]byte, error) {
	info, err := r.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("%s must be a regular file", path)
	}
	return r.ReadFile(path)
}

func registerService(r *os.Root, original []byte, alias string, s Service) error {
	var doc yaml.Node
	if err := yaml.Unmarshal(original, &doc); err != nil {
		return err
	}
	mapping := doc.Content[0]
	var services *yaml.Node
	for i := 0; i < len(mapping.Content); i += 2 {
		if mapping.Content[i].Value == "services" {
			services = mapping.Content[i+1]
			break
		}
	}
	if services == nil {
		services = &yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
		mapping.Content = append(mapping.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: "services"}, services)
	}
	if services.Tag == "!!null" {
		*services = yaml.Node{Kind: yaml.MappingNode, Tag: "!!map"}
	}
	if services.Kind != yaml.MappingNode {
		return errors.New("services must be a mapping")
	}
	var entry yaml.Node
	if err := entry.Encode(s); err != nil {
		return err
	}
	services.Content = append(services.Content, &yaml.Node{Kind: yaml.ScalarNode, Value: alias}, &entry)
	var buf bytes.Buffer
	enc := yaml.NewEncoder(&buf)
	enc.SetIndent(2)
	if err := enc.Encode(&doc); err != nil {
		return err
	}
	if err := enc.Close(); err != nil {
		return err
	}
	info, err := r.Lstat(ManifestFile)
	if err != nil {
		return err
	}
	return replaceFile(r, ManifestFile, original, buf.Bytes(), info.Mode().Perm())
}

// WithStackLock serializes manifest, configuration and runtime mutations in this stack.
func WithStackLock(ctx context.Context, root string, fn func() error) error {
	real, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	return scaffold.WithDirectoryLock(ctx, real, func(r *os.Root) error {
		if err := checkOpenPath(r, root); err != nil {
			return err
		}
		return fn()
	})
}
