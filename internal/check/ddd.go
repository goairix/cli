// Package check provides local environment diagnostics, DDD layer boundary checks,
// and cross-service template/dependency/governance drift inspection.
package check

import (
	"bytes"
	"context"
	"errors"
	"go/ast"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
)

// Violation represents one DDD layering boundary violation detected via Go import AST analysis.
type Violation struct {
	File   string `json:"file"`
	Line   int    `json:"line"`
	Layer  string `json:"layer"`
	Import string `json:"import"`
	Rule   string `json:"rule"`
}

var forbiddenDomainExternalPrefixes = []string{
	"github.com/gin-gonic/gin",
	"gorm.io/gorm",
	"google.golang.org/grpc",
	"github.com/gorilla/websocket",
	"github.com/rabbitmq/amqp091-go",
	"github.com/redis/go-redis/",
}

// CheckDDD scans non-test Go files under internal/{domain,application,interfaces} and verifies DDD import boundaries.
func CheckDDD(serviceDir, modulePath string) ([]Violation, error) {
	var violations []Violation
	layers := []struct {
		name string
		dir  string
	}{
		{"domain", filepath.Join(serviceDir, "internal", "domain")},
		{"application", filepath.Join(serviceDir, "internal", "application")},
		{"interfaces", filepath.Join(serviceDir, "internal", "interfaces")},
	}

	fset := token.NewFileSet()
	for _, layer := range layers {
		if _, err := os.Stat(layer.dir); errors.Is(err, os.ErrNotExist) {
			continue
		}
		err := filepath.WalkDir(layer.dir, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return walkErr
			}
			if d.IsDir() {
				return nil
			}
			name := d.Name()
			if !strings.HasSuffix(name, ".go") || strings.HasSuffix(name, "_test.go") {
				return nil
			}
			file, err := parser.ParseFile(fset, path, nil, parser.ImportsOnly)
			if err != nil {
				return nil
			}
			rel, err := filepath.Rel(serviceDir, path)
			if err != nil {
				rel = path
			}
			rel = filepath.ToSlash(rel)
			violations = append(violations, checkParsedFile(fset, file, layer.name, modulePath, rel)...)
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return violations, nil
}

// CheckDDDStaged checks only Git-staged non-test Go files under internal/{domain,application,interfaces},
// reading the staged blob contents so partially staged files match what will be committed.
func CheckDDDStaged(ctx context.Context, serviceDir, modulePath string) ([]Violation, error) {
	out, err := exec.CommandContext(ctx, "git", "-C", serviceDir, "diff", "--cached", "--name-only", "--diff-filter=ACMR", "-z").Output()
	if err != nil {
		return nil, err
	}
	if len(out) == 0 {
		return nil, nil
	}
	fset := token.NewFileSet()
	var violations []Violation
	for entry := range bytes.SplitSeq(out, []byte{0}) {
		rel := filepath.ToSlash(string(entry))
		if rel == "" || !strings.HasSuffix(rel, ".go") || strings.HasSuffix(rel, "_test.go") {
			continue
		}
		layer := layerForRelPath(rel)
		if layer == "" {
			continue
		}
		blob, err := exec.CommandContext(ctx, "git", "-C", serviceDir, "show", ":"+rel).Output()
		if err != nil {
			continue
		}
		file, err := parser.ParseFile(fset, rel, blob, parser.ImportsOnly)
		if err != nil {
			continue
		}
		violations = append(violations, checkParsedFile(fset, file, layer, modulePath, rel)...)
	}
	return violations, nil
}

func layerForRelPath(rel string) string {
	switch {
	case strings.HasPrefix(rel, "internal/domain/"):
		return "domain"
	case strings.HasPrefix(rel, "internal/application/"):
		return "application"
	case strings.HasPrefix(rel, "internal/interfaces/"):
		return "interfaces"
	default:
		return ""
	}
}

func checkParsedFile(fset *token.FileSet, file *ast.File, layer, modulePath, rel string) []Violation {
	var violations []Violation
	for _, imp := range file.Imports {
		impPath, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			continue
		}
		if rule := checkLayerImport(layer, modulePath, impPath); rule != "" {
			violations = append(violations, Violation{
				File:   rel,
				Line:   fset.Position(imp.Pos()).Line,
				Layer:  layer,
				Import: impPath,
				Rule:   rule,
			})
		}
	}
	return violations
}

func checkLayerImport(layer, modulePath, imp string) string {
	internalPrefix := modulePath + "/internal/"
	switch layer {
	case "domain":
		for _, forbidden := range []string{"application", "interfaces", "infrastructure", "di"} {
			if imp == internalPrefix+forbidden || strings.HasPrefix(imp, internalPrefix+forbidden+"/") {
				return "domain layer must not depend on internal/" + forbidden
			}
		}
		for _, ext := range forbiddenDomainExternalPrefixes {
			if imp == ext || strings.HasPrefix(imp, ext+"/") || (strings.HasSuffix(ext, "/") && strings.HasPrefix(imp, ext)) {
				return "domain layer must not depend on external framework " + strings.TrimSuffix(ext, "/")
			}
		}
	case "application":
		for _, forbidden := range []string{"interfaces", "di"} {
			if imp == internalPrefix+forbidden || strings.HasPrefix(imp, internalPrefix+forbidden+"/") {
				return "application layer must not depend on internal/" + forbidden
			}
		}
		if imp == internalPrefix+"infrastructure/persistence" || strings.HasPrefix(imp, internalPrefix+"infrastructure/persistence/") {
			return "application layer must not depend directly on infrastructure/persistence"
		}
	case "interfaces":
		if imp == internalPrefix+"infrastructure/persistence" || strings.HasPrefix(imp, internalPrefix+"infrastructure/persistence/") {
			return "interfaces layer must not bypass application layer to import infrastructure/persistence"
		}
	}
	return ""
}
