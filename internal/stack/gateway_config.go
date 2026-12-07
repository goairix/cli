package stack

import (
	"fmt"
	"strings"

	"gopkg.in/yaml.v3"
)

// Keep the project's gateway policy and apply the network bindings owned by this stack.
func mergeGatewayConfig(source []byte, bindings map[string]any, g *Gateway) (map[string]any, error) {
	base, err := decodeDocument(source)
	if err != nil {
		return nil, fmt.Errorf("gateway.yaml: %w", err)
	}
	if g.Repo == "" {
		// Identify the pinned example by its YAML values, including after formatting-only edits.
		canonical, err := yaml.Marshal(base)
		if err != nil {
			return nil, err
		}
		if digest(canonical) == gatewayExampleDigest {
			return bindings, nil
		}
	}
	if err := normalizeGatewayKeys(base, "routes", "config_center"); err != nil {
		return nil, err
	}
	if g.RoutesFrom.Type == "file" {
		generated := bindings["routes"].([]any)
		routes, err := mergeGatewayRoutes(base["routes"], generated)
		if err != nil {
			return nil, err
		}
		bindings["routes"] = routes
		delete(base, "config_center")
	} else {
		// Remote routes are read from their own document.
		delete(base, "routes")
	}
	if err := overlayGateway(base, bindings); err != nil {
		return nil, err
	}
	return base, nil
}

func overlayGateway(base, bindings map[string]any) error {
	for key, v := range bindings {
		if err := normalizeGatewayKeys(base, key); err != nil {
			return err
		}
		nested, ok := v.(map[string]any)
		if ok && base[key] != nil {
			old, ok := base[key].(map[string]any)
			if !ok {
				return fmt.Errorf("gateway.yaml: %s must be a mapping", key)
			}
			if err := overlayGateway(old, nested); err != nil {
				return err
			}
			continue
		}
		base[key] = v
	}
	return nil
}

// Viper accepts mixed-case YAML keys; overlaying another spelling would make the effective policy ambiguous.
func normalizeGatewayKeys(doc map[string]any, keys ...string) error {
	for _, key := range keys {
		for spelling, value := range doc {
			if spelling == key || !strings.EqualFold(spelling, key) {
				continue
			}
			if _, ok := doc[key]; ok {
				return fmt.Errorf("gateway.yaml: duplicate field %s", key)
			}
			delete(doc, spelling)
			doc[key] = value
		}
	}
	return nil
}

// An equivalent project route retains its middleware, authentication and other policy.
func mergeGatewayRoutes(value any, generated []any) ([]any, error) {
	var routes []any
	if value != nil {
		var ok bool
		routes, ok = value.([]any)
		if !ok {
			return nil, fmt.Errorf("gateway.yaml: routes must be a list")
		}
	}
	for _, raw := range routes {
		route, ok := raw.(map[string]any)
		if !ok {
			return nil, fmt.Errorf("gateway.yaml: invalid route")
		}
		if err := normalizeGatewayKeys(route, "name", "prefix", "service", "strip_prefix"); err != nil {
			return nil, err
		}
	}
	projectRoutes := routes
	for _, raw := range generated {
		expected := raw.(map[string]any)
		found := false
		for _, raw := range routes {
			route := raw.(map[string]any)
			if route["name"] != expected["name"] && route["prefix"] != expected["prefix"] {
				continue
			}
			strip := route["strip_prefix"]
			if strip == nil {
				strip = false
			}
			if found || route["service"] != expected["service"] || route["prefix"] != expected["prefix"] || strip != expected["strip_prefix"] {
				return nil, fmt.Errorf("gateway.yaml: route conflicts with stack route %s (%s)", expected["name"], expected["prefix"])
			}
			found = true
		}
		if !found {
			// The gateway matches the longest literal prefix. Only an explicit child may replace project policy.
			prefix := expected["prefix"].(string)
			for _, raw := range projectRoutes {
				parent, _ := raw.(map[string]any)["prefix"].(string)
				if parent != "" && strings.HasPrefix(prefix, parent) {
					return nil, fmt.Errorf("gateway.yaml: declare the route %q explicitly to preserve the policy under %q", prefix, parent)
				}
			}
			routes = append(routes, expected)
		}
	}
	if routes == nil {
		routes = []any{}
	}
	return routes, nil
}
