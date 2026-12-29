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
		if isDefaultGatewayExampleDigest(digest(canonical)) {
			return bindings, nil
		}
	}
	if err := normalizeConfigKeys(base, "routes", "config_center"); err != nil {
		return nil, err
	}
	routes, err := mergeGatewayRoutes(base["routes"], bindings["routes"].([]any))
	if err != nil {
		return nil, err
	}
	bindings["routes"] = routes
	delete(base, "config_center")
	if err := overlayConfig(base, bindings); err != nil {
		return nil, err
	}
	return base, nil
}

func overlayConfig(base, bindings map[string]any) error {
	for key, v := range bindings {
		if err := normalizeConfigKeys(base, key); err != nil {
			return err
		}
		nested, ok := v.(map[string]any)
		if ok && base[key] != nil {
			old, ok := base[key].(map[string]any)
			if !ok {
				return fmt.Errorf("%s must be a mapping", key)
			}
			if err := overlayConfig(old, nested); err != nil {
				return err
			}
			continue
		}
		base[key] = v
	}
	return nil
}

// Viper accepts mixed-case YAML keys; overlaying another spelling would make the effective policy ambiguous.
func normalizeConfigKeys(doc map[string]any, keys ...string) error {
	for _, key := range keys {
		for spelling, value := range doc {
			if spelling == key || !strings.EqualFold(spelling, key) {
				continue
			}
			if _, ok := doc[key]; ok {
				return fmt.Errorf("duplicate field %s", key)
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
		if err := normalizeConfigKeys(route, "name", "prefix", "service", "strip_prefix"); err != nil {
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
			// Gateway v1.0 matches routes on path-segment boundaries. Only an explicit child may replace project policy.
			prefix := expected["prefix"].(string)
			for _, raw := range projectRoutes {
				parent, _ := raw.(map[string]any)["prefix"].(string)
				if hasPathSegmentPrefix(prefix, parent) {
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

// hasPathSegmentPrefix reports whether path lies under parent on a path-segment boundary,
// matching gateway v1.0 route prefix matching semantics.
func hasPathSegmentPrefix(path, parent string) bool {
	if parent == "" {
		return false
	}
	if parent == "/" {
		return strings.HasPrefix(path, "/")
	}
	trimmed := strings.TrimRight(parent, "/")
	if trimmed == "" {
		return strings.HasPrefix(path, "/")
	}
	return path == trimmed || strings.HasPrefix(path, trimmed+"/")
}

// gatewayConfigReferencesService reports whether a gateway.yaml document declares
// at least one route whose target `service` matches serviceName.
func gatewayConfigReferencesService(source []byte, serviceName string) bool {
	if len(source) == 0 || strings.TrimSpace(serviceName) == "" {
		return false
	}
	base, err := decodeDocument(source)
	if err != nil {
		return false
	}
	if err := normalizeConfigKeys(base, "routes"); err != nil {
		return false
	}
	routes, ok := base["routes"].([]any)
	if !ok {
		return false
	}
	for _, raw := range routes {
		route, ok := raw.(map[string]any)
		if !ok {
			continue
		}
		for k, v := range route {
			if strings.EqualFold(k, "service") {
				if svc, ok := v.(string); ok && strings.TrimSpace(svc) == serviceName {
					return true
				}
			}
		}
	}
	return false
}

// serviceExposedOnGateway reports whether a workspace HTTP service should register
// with the gateway (registry mode) or receive a static upstream entry (static mode).
func serviceExposedOnGateway(p WorkspacePlan, s ServicePlan) bool {
	if !p.Manifest.GatewayEnabled() || !s.HTTPEnabled || s.PendingClone {
		return false
	}
	if s.Binding.Route != nil {
		return true
	}
	if p.Manifest.Gateway.PreserveRoutes {
		return true
	}
	return p.Gateway != nil && gatewayConfigReferencesService(p.Gateway.Config, s.Name)
}
