package stack

import (
	"encoding/json"
	"fmt"
	"io"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// HTTPRouteInfo describes one gateway-to-service HTTP route mapping.
type HTTPRouteInfo struct {
	Prefix      string `json:"prefix"`
	GatewayURL  string `json:"gateway_url,omitempty"`
	Service     string `json:"service"`
	AppName     string `json:"app_name"`
	Upstream    string `json:"upstream,omitempty"`
	StripPrefix bool   `json:"strip_prefix"`
}

// GRPCEdgeInfo describes one service-to-service gRPC client binding.
type GRPCEdgeInfo struct {
	From     string `json:"from"`
	Key      string `json:"key"`
	To       string `json:"to"`
	Endpoint string `json:"endpoint,omitempty"`
}

// ServiceEndpointInfo describes the local network endpoints of one service.
type ServiceEndpointInfo struct {
	Alias     string `json:"alias"`
	AppName   string `json:"app_name"`
	HTTP      string `json:"http,omitempty"`
	GRPC      string `json:"grpc,omitempty"`
	WebSocket string `json:"websocket,omitempty"`
	Health    string `json:"health,omitempty"`
}

// RoutesReport aggregates HTTP routes, direct service endpoints, and gRPC topology for a workspace.
type RoutesReport struct {
	Workspace          string                `json:"workspace"`
	GatewayEnabled     bool                  `json:"gateway_enabled"`
	GatewayListen      string                `json:"gateway_listen,omitempty"`
	GatewayRoutePrefix string                `json:"gateway_route_prefix,omitempty"`
	GatewayDiscovery   string                `json:"gateway_discovery,omitempty"`
	GatewayConfigMode  string                `json:"gateway_config_mode,omitempty"`
	HTTPRoutes         []HTTPRouteInfo       `json:"http_routes,omitempty"`
	Endpoints          []ServiceEndpointInfo `json:"endpoints,omitempty"`
	GRPCEdges          []GRPCEdgeInfo        `json:"grpc_edges,omitempty"`
}

// InspectRoutes computes the full HTTP routing table, service endpoints, and gRPC dependency graph.
func InspectRoutes(root string) (RoutesReport, error) {
	root, err := checkStackDirectory(root)
	if err != nil {
		return RoutesReport{}, err
	}
	m, err := Load(root)
	if err != nil {
		return RoutesReport{}, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return RoutesReport{}, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, false)
	if err != nil {
		return RoutesReport{}, err
	}

	report := RoutesReport{
		Workspace:      m.Name,
		GatewayEnabled: m.GatewayEnabled(),
	}
	if m.GatewayEnabled() {
		report.GatewayListen = m.Gateway.EffectiveListen()
		report.GatewayRoutePrefix = m.Gateway.EffectiveRoutePrefix()
		report.GatewayDiscovery = m.Gateway.EffectiveDiscovery()
		report.GatewayConfigMode = m.EffectiveGatewayConfigMode()
	}

	for _, s := range plan.Services {
		sp := ports.Services[s.Alias]
		ep := ServiceEndpointInfo{
			Alias:   s.Alias,
			AppName: s.Name,
		}
		if sp.HTTP > 0 {
			ep.HTTP = fmt.Sprintf("http://127.0.0.1:%d", sp.HTTP)
		}
		if sp.GRPC > 0 {
			ep.GRPC = fmt.Sprintf("127.0.0.1:%d", sp.GRPC)
		}
		if sp.WS > 0 {
			ep.WebSocket = fmt.Sprintf("ws://127.0.0.1:%d", sp.WS)
		}
		if sp.Health > 0 {
			ep.Health = fmt.Sprintf("http://127.0.0.1:%d", sp.Health)
		}
		report.Endpoints = append(report.Endpoints, ep)

		if s.Binding.Route != nil && s.Binding.Route.Prefix != "" {
			r := HTTPRouteInfo{
				Prefix:      s.Binding.Route.Prefix,
				Service:     s.Alias,
				AppName:     s.Name,
				StripPrefix: s.Binding.Route.StripPrefix,
			}
			if m.GatewayEnabled() {
				r.GatewayURL = m.Gateway.JoinRouteURL(s.Binding.Route.Prefix) + "/*"
			}
			if sp.HTTP > 0 {
				r.Upstream = fmt.Sprintf("http://127.0.0.1:%d", sp.HTTP)
			}
			report.HTTPRoutes = append(report.HTTPRoutes, r)
		}

		clientKeys := make([]string, 0, len(s.Binding.GRPCClients))
		for k := range s.Binding.GRPCClients {
			clientKeys = append(clientKeys, k)
		}
		slices.Sort(clientKeys)
		for _, k := range clientKeys {
			gt := s.Binding.GRPCClients[k]
			to := gt.Target
			if to == "" {
				to = gt.ServiceName
			}
			if to == "" {
				to = gt.Address
			}
			edge := GRPCEdgeInfo{
				From:     s.Alias,
				Key:      k,
				To:       to,
				Endpoint: gt.Address,
			}
			if edge.Endpoint == "" && gt.Target != "" {
				if tp := ports.Services[gt.Target]; tp.GRPC > 0 {
					edge.Endpoint = fmt.Sprintf("127.0.0.1:%d", tp.GRPC)
				}
			} else if edge.Endpoint == "" && gt.ServiceName != "" {
				edge.Endpoint = "discovery (etcd)"
			}
			report.GRPCEdges = append(report.GRPCEdges, edge)
		}
	}

	// Also surface cross-service local api links (zero-config etcd discovery) that don't have explicit grpcClients entries.
	if links, err := ListLocalLinks(root); err == nil && len(links) > 0 {
		apiModToAlias := map[string]string{}
		for _, s := range plan.Services {
			if s.Module != "" {
				apiModToAlias[strings.TrimSuffix(s.Module, "/")+"/api"] = s.Alias
			}
		}
		for _, l := range links {
			peerAlias, ok := apiModToAlias[l.Module]
			if !ok || peerAlias == l.Caller {
				continue
			}
			exists := false
			for _, e := range report.GRPCEdges {
				if e.From == l.Caller && e.To == peerAlias {
					exists = true
					break
				}
			}
			if exists {
				continue
			}
			ep := "discovery (etcd)"
			if !m.EtcdEnabled() {
				if tp := ports.Services[peerAlias]; tp.GRPC > 0 {
					ep = fmt.Sprintf("127.0.0.1:%d", tp.GRPC)
				}
			}
			report.GRPCEdges = append(report.GRPCEdges, GRPCEdgeInfo{
				From:     l.Caller,
				Key:      "api",
				To:       peerAlias,
				Endpoint: ep,
			})
		}
	}

	return report, nil
}

// WriteRoutes formats RoutesReport as human-readable tables or JSON.
func WriteRoutes(r RoutesReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(r)
	}
	if _, err := fmt.Fprintf(out, lang.Text("Workspace routes: %s\n", "工作区路由与拓扑：%s\n"), r.Workspace); err != nil {
		return err
	}
	if r.GatewayEnabled {
		prefixInfo := ""
		if r.GatewayRoutePrefix != "" {
			prefixInfo = fmt.Sprintf(lang.Text(", routePrefix=%s", "，全局前缀=%s"), r.GatewayRoutePrefix)
		}
		if _, err := fmt.Fprintf(out, lang.Text("Gateway: http://%s (discovery=%s, config=%s%s)\n", "托管网关：http://%s（发现模式=%s，配置模式=%s%s）\n"),
			r.GatewayListen, r.GatewayDiscovery, r.GatewayConfigMode, prefixInfo); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(out, lang.Text("Gateway: disabled", "托管网关：未启用")); err != nil {
			return err
		}
	}

	if _, err := fmt.Fprintln(out, lang.Text("\nHTTP Routes:", "\nHTTP 网关路由：")); err != nil {
		return err
	}
	if len(r.HTTPRoutes) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  (none)", "  （无）")); err != nil {
			return err
		}
	} else {
		for _, rt := range r.HTTPRoutes {
			entry := rt.Prefix
			if rt.GatewayURL != "" {
				entry = rt.GatewayURL
			}
			upstream := rt.Upstream
			if upstream == "" {
				upstream = "-"
			}
			if _, err := fmt.Fprintf(out, "  %-42s -> %-14s (%s, stripPrefix=%t)\n", entry, rt.Service, upstream, rt.StripPrefix); err != nil {
				return err
			}
		}
	}

	if _, err := fmt.Fprintln(out, lang.Text("\nService Endpoints:", "\n服务直连端口：")); err != nil {
		return err
	}
	if len(r.Endpoints) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  (none)", "  （无）")); err != nil {
			return err
		}
	} else {
		for _, ep := range r.Endpoints {
			var parts []string
			if ep.HTTP != "" {
				parts = append(parts, "http="+ep.HTTP)
			}
			if ep.GRPC != "" {
				parts = append(parts, "grpc="+ep.GRPC)
			}
			if ep.WebSocket != "" {
				parts = append(parts, "ws="+ep.WebSocket)
			}
			if ep.Health != "" {
				parts = append(parts, "health="+ep.Health)
			}
			if len(parts) == 0 {
				parts = append(parts, "-")
			}
			if _, err := fmt.Fprintf(out, "  %-14s %s\n", ep.Alias, strings.Join(parts, "  ")); err != nil {
				return err
			}
		}
	}

	if _, err := fmt.Fprintln(out, lang.Text("\ngRPC Dependencies:", "\ngRPC 调用拓扑：")); err != nil {
		return err
	}
	if len(r.GRPCEdges) == 0 {
		if _, err := fmt.Fprintln(out, lang.Text("  (none)", "  （无）")); err != nil {
			return err
		}
	} else {
		for _, e := range r.GRPCEdges {
			ep := e.Endpoint
			if ep == "" {
				ep = "registry"
			}
			if _, err := fmt.Fprintf(out, "  %s --[%s]--> %s (%s)\n", e.From, e.Key, e.To, ep); err != nil {
				return err
			}
		}
	}
	return nil
}

// writeStartupSummary prints a concise developer-friendly summary table at the end of stack up.
func writeStartupSummary(root string, m Manifest, plan WorkspacePlan, ports AllocatedPorts, store *pidStore, lang locale.Language, out io.Writer) {
	if out == nil {
		return
	}
	_, _ = fmt.Fprintln(out)
	_, _ = fmt.Fprintf(out, lang.Text("=== Workspace %s Ready ===\n", "=== 本地开发工作区 %s 已就绪 ===\n"), m.Name)

	if rec, ok := store.Processes["gateway"]; ok && processAlive(rec.PID) {
		_, _ = fmt.Fprintf(out, lang.Text("  Gateway:  http://%s (PID %d)\n", "  托管网关：http://%s（PID %d）\n"), rec.Listen, rec.PID)
	}

	for _, s := range plan.Services {
		rec, ok := store.Processes[s.Alias]
		if !ok || !processAlive(rec.PID) {
			continue
		}
		var parts []string
		if rec.Ports.HTTP > 0 {
			parts = append(parts, fmt.Sprintf("http=:%d", rec.Ports.HTTP))
		}
		if rec.Ports.GRPC > 0 {
			parts = append(parts, fmt.Sprintf("grpc=:%d", rec.Ports.GRPC))
		}
		if rec.Ports.WS > 0 {
			parts = append(parts, fmt.Sprintf("ws=:%d", rec.Ports.WS))
		}
		routeHint := ""
		if m.GatewayEnabled() && s.Binding.Route != nil && s.Binding.Route.Prefix != "" {
			routeHint = fmt.Sprintf("  route=%s", m.Gateway.JoinRouteURL(s.Binding.Route.Prefix))
		}
		_, _ = fmt.Fprintf(out, "  %-10s PID=%-6d %s%s\n", s.Alias, rec.PID, strings.Join(parts, " "), routeHint)
	}

	var infraLines []string
	if m.EtcdEnabled() && ports.Etcd > 0 {
		line := fmt.Sprintf("etcd=127.0.0.1:%d", ports.Etcd)
		if m.EtcdUIEnabled() && ports.EtcdUI > 0 {
			line += fmt.Sprintf(" (UI: http://127.0.0.1:%d)", ports.EtcdUI)
		}
		infraLines = append(infraLines, line)
	}
	if m.PostgresEnabled() && ports.Postgres > 0 {
		infraLines = append(infraLines, fmt.Sprintf("postgres=%s:%d", m.Infra.Postgres.EffectiveHost(), ports.Postgres))
	}
	if m.MySQLEnabled() && ports.MySQL > 0 {
		infraLines = append(infraLines, fmt.Sprintf("mysql=%s:%d", m.Infra.MySQL.EffectiveHost(), ports.MySQL))
	}
	if m.RedisEnabled() && ports.Redis > 0 {
		infraLines = append(infraLines, fmt.Sprintf("redis=%s:%d", m.Infra.Redis.EffectiveHost(), ports.Redis))
	}
	if m.RabbitMQEnabled() && ports.RabbitMQ > 0 {
		line := fmt.Sprintf("rabbitmq=%s:%d", m.Infra.RabbitMQ.EffectiveHost(), ports.RabbitMQ)
		if m.RabbitMQLocal() && ports.RabbitMQUI > 0 {
			line += fmt.Sprintf(" (UI: http://127.0.0.1:%d)", ports.RabbitMQUI)
		}
		infraLines = append(infraLines, line)
	}
	if m.MinIOEnabled() && ports.MinIO > 0 {
		line := fmt.Sprintf("minio=http://%s:%d", m.Infra.MinIO.EffectiveHost(), ports.MinIO)
		if m.MinIOLocal() && ports.MinIOUI > 0 {
			line += fmt.Sprintf(" (Console: http://127.0.0.1:%d)", ports.MinIOUI)
		}
		infraLines = append(infraLines, line)
	}
	if len(infraLines) > 0 {
		_, _ = fmt.Fprintln(out, lang.Text("  Infra:", "  中间件："))
		for _, l := range infraLines {
			_, _ = fmt.Fprintf(out, "    - %s\n", l)
		}
	}
	_ = root
	_, _ = fmt.Fprintln(out, lang.Text(
		"  Tips: goairix stack logs -f | stack routes | stack open | stack down",
		"  常用命令：goairix stack logs -f | stack routes | stack open | stack down",
	))
}
