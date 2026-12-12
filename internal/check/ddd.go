// Package check provides local environment diagnostics, DDD layer boundary checks,
// and cross-service template/dependency/governance drift inspection.
package check

import (
	"errors"
	"go/parser"
	"go/token"
	"io/fs"
	"os"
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
			for _, imp := range file.Imports {
				impPath, err := strconv.Unquote(imp.Path.Value)
				if err != nil {
					continue
				}
				if rule := checkLayerImport(layer.name, modulePath, impPath); rule != "" {
					violations = append(violations, Violation{
						File:   rel,
						Line:   fset.Position(imp.Pos()).Line,
						Layer:  layer.name,
						Import: impPath,
						Rule:   rule,
					})
				}
			}
			return nil
		})
		if err != nil {
			return nil, err
		}
	}
	return violations, nil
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
