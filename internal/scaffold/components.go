package scaffold

import (
	"slices"
	"sort"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// Catalog describes the choices supported by one template pack.
type Catalog struct {
	Components map[string]Component `json:"components"`
	Aliases    map[string][]string  `json:"aliases"`
	Entries    []string             `json:"entries"`
}

// Component declares dependencies implied by a choice and the roles it needs.
type Component struct {
	Requires    []string          `json:"requires,omitempty"`
	RequiresAny []string          `json:"requires_any,omitempty"`
	Since       string            `json:"since,omitempty"`
	Modules     map[string]string `json:"modules,omitempty"`
}

// Resolve expands aliases and dependencies before checking the complete selection.
func (c Catalog) Resolve(existing, requested []string) ([]string, error) {
	selected := map[string]bool{}
	pending := append(slices.Clone(existing), requested...)
	expanded := map[string]bool{}
	for len(pending) > 0 {
		name := pending[0]
		pending = pending[1:]
		if expanded[name] {
			continue
		}
		expanded[name] = true
		if aliases, ok := c.Aliases[name]; ok {
			pending = append(pending, aliases...)
			continue
		}
		item, ok := c.Components[name]
		if !ok {
			return nil, locale.Errorf("unknown component %q", "未知组件 %q", name)
		}
		selected[name] = true
		pending = append(pending, item.Requires...)
	}
	var result []string
	for name := range selected {
		result = append(result, name)
	}
	sort.Strings(result)
	for _, name := range result {
		anyOf := c.Components[name].RequiresAny
		if len(anyOf) > 0 && !slices.ContainsFunc(anyOf, func(k string) bool { return selected[k] }) {
			return nil, locale.Errorf("%s requires one of %s", "%s 至少需要一个配套组件：%s", name, strings.Join(anyOf, ", "))
		}
	}
	if !slices.ContainsFunc(c.Entries, func(k string) bool { return selected[k] }) {
		return nil, locale.Errorf("select a service entry (%s)", "请至少选择一个服务入口（%s）", strings.Join(c.Entries, ", "))
	}
	return result, nil
}
