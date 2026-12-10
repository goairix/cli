package stack

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"sort"

	"github.com/goairix/cli/internal/locale"
)

type planJSON struct {
	Stack           string                  `json:"stack"`
	LockPresent     bool                    `json:"lock_present"`
	ComposeServices []string                `json:"compose_services,omitempty"`
	Backends        map[string]backendJSON  `json:"backends,omitempty"`
	ConfigCenter    *configCenterJSON       `json:"config_center,omitempty"`
	Registry        *registryJSON           `json:"registry,omitempty"`
	Gateway         *gatewayPlanJSON        `json:"gateway,omitempty"`
	Services        []servicePlanJSON       `json:"services,omitempty"`
}

type backendJSON struct {
	Driver    string   `json:"driver"`
	Mode      string   `json:"mode"`
	Members   int      `json:"members,omitempty"`
	ClusterID string   `json:"cluster_id,omitempty"`
	Endpoints []string `json:"endpoints,omitempty"`
}

type configCenterJSON struct {
	Backend   string `json:"backend"`
	KeyPrefix string `json:"key_prefix"`
}

type registryBindingJSON struct {
	Backend string `json:"backend"`
	Prefix  string `json:"prefix"`
}

type registryJSON struct {
	HTTP *registryBindingJSON `json:"http,omitempty"`
	GRPC *registryBindingJSON `json:"grpc,omitempty"`
}

type gatewayConfigSourceJSON struct {
	Type    string `json:"type"`
	Backend string `json:"backend,omitempty"`
	Key     string `json:"key,omitempty"`
	File    string `json:"file,omitempty"`
}

type gatewayPlanJSON struct {
	Mode         string                  `json:"mode"`
	Discovery    string                  `json:"discovery"`
	Listen       string                  `json:"listen,omitempty"`
	BaseURL      string                  `json:"base_url,omitempty"`
	Path         string                  `json:"path,omitempty"`
	PendingClone bool                    `json:"pending_clone,omitempty"`
	ConfigFrom   gatewayConfigSourceJSON `json:"config_from"`
}

type routeJSON struct {
	Prefix      string `json:"prefix"`
	StripPrefix bool   `json:"strip_prefix"`
}

type grpcClientJSON struct {
	Mode        string `json:"mode"`
	Address     string `json:"address,omitempty"`
	ServiceName string `json:"service_name,omitempty"`
}

type servicePlanJSON struct {
	Alias        string                    `json:"alias"`
	Name         string                    `json:"name,omitempty"`
	Module       string                    `json:"module,omitempty"`
	Path         string                    `json:"path"`
	PendingClone bool                      `json:"pending_clone,omitempty"`
	ConfigFile   string                    `json:"config_file"`
	ConfigKey    string                    `json:"config_key,omitempty"`
	SeedFile     string                    `json:"seed_file,omitempty"`
	EnvFile      string                    `json:"env_file,omitempty"`
	SecretRefs   map[string]string         `json:"secret_refs,omitempty"`
	HTTPEnabled  bool                      `json:"http_enabled"`
	HTTPPort     int                       `json:"http_port,omitempty"`
	HTTPPublish  string                    `json:"http_publish,omitempty"`
	HTTPRoute    *routeJSON                `json:"http_route,omitempty"`
	GRPCEnabled  bool                      `json:"grpc_enabled"`
	GRPCPort     int                       `json:"grpc_port,omitempty"`
	GRPCRegister bool                      `json:"grpc_register,omitempty"`
	GRPCClients  map[string]grpcClientJSON `json:"grpc_clients,omitempty"`
}

// WriteJSON encodes the redacted offline deployment plan as indented JSON.
func (p *Plan) WriteJSON(out io.Writer) error {
	doc := planJSON{
		Stack:           p.Manifest.Name,
		LockPresent:     p.lockPresent,
		ComposeServices: p.composeServices,
	}
	if len(p.Manifest.Backends) > 0 {
		doc.Backends = make(map[string]backendJSON, len(p.Manifest.Backends))
		for _, name := range keys(p.Manifest.Backends) {
			b := p.Manifest.Backends[name]
			doc.Backends[name] = backendJSON{
				Driver:    b.Driver,
				Mode:      b.Mode,
				Members:   b.Members,
				ClusterID: b.ClusterID,
				Endpoints: b.Endpoints,
			}
		}
	}
	if c := p.Manifest.ConfigCenter; c != nil {
		doc.ConfigCenter = &configCenterJSON{Backend: c.Backend, KeyPrefix: c.KeyPrefix}
	}
	if r := p.Manifest.Registry; r != nil {
		reg := &registryJSON{}
		if r.HTTP != nil {
			reg.HTTP = &registryBindingJSON{Backend: r.HTTP.Backend, Prefix: r.HTTP.Prefix}
		}
		if r.GRPC != nil {
			reg.GRPC = &registryBindingJSON{Backend: r.GRPC.Backend, Prefix: r.GRPC.Prefix}
		}
		doc.Registry = reg
	}
	if g := p.Manifest.Gateway; g != nil {
		gw := &gatewayPlanJSON{
			Mode:      g.Mode,
			Discovery: g.Discovery,
			Listen:    g.Listen,
			BaseURL:   g.BaseURL,
			ConfigFrom: gatewayConfigSourceJSON{
				Type:    g.ConfigFrom.Type,
				Backend: g.ConfigFrom.Backend,
				Key:     g.ConfigFrom.Key,
				File:    g.ConfigFrom.File,
			},
		}
		if p.gateway != nil {
			gw.Path = p.gateway.Path
			gw.PendingClone = p.gateway.PendingClone
		}
		doc.Gateway = gw
	}
	for _, s := range p.Services {
		cfgFile := s.Binding.ConfigFile
		if cfgFile == "" {
			cfgFile = "configs/config.yaml"
		}
		item := servicePlanJSON{
			Alias:        s.Alias,
			Name:         s.Name,
			Module:       s.Module,
			Path:         s.Path,
			PendingClone: s.PendingClone,
			ConfigFile:   cfgFile,
			ConfigKey:    s.Binding.ConfigKey,
			SeedFile:     s.Binding.SeedFile,
			EnvFile:      s.Binding.EnvFile,
			SecretRefs:   s.SecretRefs,
			HTTPEnabled:  s.HTTPEnabled,
			GRPCEnabled:  s.GRPCEnabled,
			GRPCRegister: s.Binding.GRPC != nil && s.Binding.GRPC.Register,
		}
		if s.HTTPEnabled {
			item.HTTPPort = s.HTTPPort
		}
		if s.GRPCEnabled {
			item.GRPCPort = s.GRPCPort
		}
		if h := s.Binding.HTTP; h != nil {
			item.HTTPPublish = h.Publish
			if h.Route != nil {
				item.HTTPRoute = &routeJSON{Prefix: h.Route.Prefix, StripPrefix: h.Route.StripPrefix}
			}
		}
		if len(s.Binding.GRPCClients) > 0 {
			item.GRPCClients = make(map[string]grpcClientJSON, len(s.Binding.GRPCClients))
			for _, name := range keys(s.Binding.GRPCClients) {
				t := s.Binding.GRPCClients[name]
				item.GRPCClients[name] = grpcClientJSON{
					Mode:        t.Mode,
					Address:     t.Address,
					ServiceName: t.ServiceName,
				}
			}
		}
		doc.Services = append(doc.Services, item)
	}
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(doc)
}

type statusResourceJSON struct {
	Kind    string `json:"kind"`
	Name    string `json:"name"`
	Service string `json:"service"`
	State   string `json:"state"`
	ID      string `json:"id,omitempty"`
}

type statusServiceJSON struct {
	Alias        string `json:"alias"`
	HTTPPort     int    `json:"http_port,omitempty"`
	GRPCPort     int    `json:"grpc_port,omitempty"`
	HTTPRegistry bool   `json:"http_registry"`
	GRPCRegistry bool   `json:"grpc_registry"`
	OutboundGRPC bool   `json:"outbound_grpc"`
	RemoteConfig bool   `json:"remote_config"`
}

type statusJSON struct {
	Project    string               `json:"project"`
	Stage      string               `json:"stage"`
	PendingDev []string             `json:"pending_dev,omitempty"`
	Resources  []statusResourceJSON `json:"resources,omitempty"`
	Services   []statusServiceJSON  `json:"services,omitempty"`
	Report     string               `json:"report"`
}

// StatusJSON collects live stack status and writes a structured JSON document to out.
func StatusJSON(ctx context.Context, root string, lang locale.Language, out io.Writer) error {
	var text bytes.Buffer
	snap, err := collectStatus(ctx, root, lang, &text)
	if err != nil {
		return err
	}
	snap.Report = text.String()
	sort.Strings(snap.PendingDev)
	enc := json.NewEncoder(out)
	enc.SetIndent("", "  ")
	return enc.Encode(snap)
}
