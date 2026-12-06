package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/goairix/cli/internal/stack"
)

const stackUsage = "goairix stack init <name> | service add|new | plan | up [--bootstrap] | status | config publish | down"

func stackCommand(ctx context.Context, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	if len(args) == 0 {
		return errors.New(stackUsage)
	}
	switch args[0] {
	case "help", "--help", "-h":
		_, err := fmt.Fprintln(out, stackUsage)
		return err
	case "init":
		if len(args) != 2 {
			return errors.New("usage: goairix stack init <name>")
		}
		m := stack.Manifest{SchemaVersion: 1, Name: args[1]}
		if tty {
			if err := stackWizard(&m, in, out); err != nil {
				return err
			}
		}
		if err := stack.Init(root, m); err != nil {
			return err
		}
		_, err := fmt.Fprintln(out, "Created stack", filepath.Join(root, m.Name))
		return err
	case "service":
		if len(args) < 3 {
			return errors.New("usage: goairix stack service add <path> [--as alias] | new <name> --go-module <module> --components <list> [--dir path] [--dry-run]")
		}
		f := flag.NewFlagSet("stack service "+args[1], flag.ContinueOnError)
		f.SetOutput(out)
		dry := f.Bool("dry-run", false, "validate without writing")
		prompts := stackPrompts{reader: bufio.NewReader(in), output: out}
		switch args[1] {
		case "add":
			as := f.String("as", "", "service alias")
			if err := f.Parse(args[3:]); err != nil {
				return err
			}
			if f.NArg() != 0 {
				return errors.New("unexpected service add arguments")
			}
			choose := func(a stack.ServiceAttachment) (stack.Service, error) {
				return prompts.attachBindings(a, tty)
			}
			if err := stack.AttachService(ctx, root, args[2], *as, choose, *dry); err != nil {
				return err
			}
		case "new":
			module := f.String("go-module", "", "Go module")
			components := f.String("components", "", "comma-separated components")
			dir := f.String("dir", "", "new destination")
			if err := f.Parse(args[3:]); err != nil {
				return err
			}
			if f.NArg() != 0 {
				return errors.New("unexpected service new arguments")
			}
			if tty {
				p := &prompts
				if *module == "" {
					*module = p.ask("Go module", "")
				}
				if *components == "" {
					*components = p.ask("Components", "http")
				}
				if p.err != nil {
					return p.err
				}
			}
			if *module == "" || *components == "" {
				return errors.New("service new requires --go-module and --components")
			}
			choices := strings.Split(*components, ",")
			for i := range choices {
				choices[i] = strings.TrimSpace(choices[i])
			}
			requested, err := newServiceBindings(tty, &prompts, root, args[2])
			if err != nil {
				return err
			}
			if *dry {
				message, err := stack.PreviewNewService(ctx, root, args[2], *module, *dir, choices, requested)
				if err != nil {
					return err
				}
				_, err = fmt.Fprintln(out, message)
				return err
			}
			if err := stack.ApplyNewService(ctx, root, args[2], *module, *dir, choices, requested, false); err != nil {
				return err
			}
		default:
			return errors.New("expected service add or new")
		}
		if *dry {
			_, err := fmt.Fprintln(out, "Validated service", args[2])
			return err
		}
		_, err := fmt.Fprintln(out, "Registered service", args[2], "in", stack.ManifestFile)
		return err
	case "up":
		if len(args) > 2 || len(args) == 2 && args[1] != "--bootstrap" {
			return errors.New("usage: goairix stack up [--bootstrap]")
		}
		return stack.Up(ctx, root, len(args) == 2)
	case "down":
		if len(args) != 1 {
			return errors.New("usage: goairix stack down")
		}
		return stack.Down(ctx, root)
	case "status":
		if len(args) != 1 {
			return errors.New("usage: goairix stack status")
		}
		status, err := stack.Status(ctx, root)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(out, status)
		return err
	case "config":
		if len(args) < 3 || args[1] != "publish" {
			return errors.New("usage: goairix stack config publish <alias> --file <yaml>")
		}
		f := flag.NewFlagSet("stack config publish", flag.ContinueOnError)
		f.SetOutput(out)
		file := f.String("file", "", "YAML document")
		if err := f.Parse(args[3:]); err != nil {
			return err
		}
		if *file == "" || f.NArg() != 0 {
			return errors.New("config publish requires --file <yaml>")
		}
		return stack.Publish(ctx, root, args[2], *file, func(message string) error { _, err := fmt.Fprintln(out, message); return err })
	case "plan":
		if len(args) != 1 {
			return errors.New("usage: goairix stack plan")
		}
		m, err := stack.Load(root)
		if err != nil {
			return err
		}
		p, err := stack.BuildPlan(root, m)
		if err != nil {
			return err
		}
		_, err = fmt.Fprint(out, p.String())
		return err
	default:
		return fmt.Errorf("unknown stack command %q\n%s", args[0], stackUsage)
	}
}

type stackPrompts struct {
	reader *bufio.Reader
	output io.Writer
	err    error
}

func (p *stackPrompts) ask(label, fallback string) string {
	if p.err != nil {
		return ""
	}
	if _, p.err = fmt.Fprintf(p.output, "%s [%s]: ", label, fallback); p.err != nil {
		return ""
	}
	var line string
	line, p.err = p.reader.ReadString('\n')
	if p.err != nil {
		return ""
	}
	if v := strings.TrimSpace(line); v != "" {
		return v
	}
	return fallback
}

func (p *stackPrompts) backend(m *stack.Manifest, purpose string) string {
	name := p.ask(purpose+" backend (use an existing name to share)", "shared")
	if _, ok := m.Backends[name]; ok || p.err != nil {
		return name
	}
	mode := p.ask("etcd source (managed/external)", "managed")
	b := stack.Backend{Driver: "etcd", Mode: mode}
	switch mode {
	case "managed":
		n := p.ask("etcd members (1/3)", "3")
		if p.err == nil {
			b.Members, p.err = strconv.Atoi(n)
		}
	case "external":
		b.Endpoints = strings.FieldsFunc(p.ask("etcd URLs (comma separated)", ""), func(r rune) bool { return r == ',' || r == ' ' })
		b.ClusterID = p.ask("Expected hexadecimal cluster ID", "")
		b.Auth.UsernameEnv = p.ask("Username environment variable", "")
		if b.Auth.UsernameEnv != "" {
			b.Auth.PasswordEnv = p.ask("Password environment variable", "")
		}
		b.TLS.CAFile = p.ask("CA certificate file (optional)", "")
	default:
		p.err = fmt.Errorf("unknown backend mode %q", mode)
	}
	m.Backends[name] = b
	return name
}

// newServiceBindings collects bindings for a project that has not been generated yet.
func newServiceBindings(tty bool, p *stackPrompts, root, alias string) (*stack.Service, error) {
	if !tty {
		return nil, nil
	}
	if p.ask("Configure deployment bindings now? (yes/no)", "no") != "yes" {
		return nil, p.err
	}
	m, err := stack.Load(root)
	if err != nil {
		return nil, err
	}
	s := &stack.Service{}
	if c := m.ConfigCenter; c != nil && p.ask("Read remote configuration? (yes/no)", "no") == "yes" {
		s.ConfigKey = p.ask("Configuration key", strings.TrimRight(c.KeyPrefix, "/")+"/"+alias)
	}
	publish := p.ask("HTTP host:port to publish (empty to skip)", "")
	var route *stack.Route
	if m.Gateway != nil {
		if prefix := p.ask("Gateway HTTP route prefix (empty to skip)", ""); prefix != "" {
			route = &stack.Route{Prefix: prefix, StripPrefix: p.ask("Strip route prefix? (yes/no)", "yes") == "yes"}
		}
	}
	if publish != "" || route != nil {
		s.HTTP = &stack.HTTPBinding{Publish: publish, Route: route}
	}
	if m.Registry != nil && m.Registry.GRPC != nil && p.ask("Register the gRPC listener? (yes/no)", "no") == "yes" {
		s.GRPC = &stack.GRPCBinding{Register: true}
	}
	p.grpcTargets(s)
	s.EnvFile = p.ask("Environment file relative to stack (optional)", "")
	return s, p.err
}

func (p *stackPrompts) grpcTargets(s *stack.Service) {
	for {
		key := p.ask("Existing gRPC client target to bind (empty to finish)", "")
		if key == "" {
			break
		}
		t := stack.GRPCTarget{Mode: p.ask("Target mode (fixed/discovery)", "fixed")}
		if t.Mode == "fixed" {
			t.Address = p.ask("Target host:port", "")
		} else {
			t.ServiceName = p.ask("Published gRPC service name", "")
		}
		if s.GRPCClients == nil {
			s.GRPCClients = map[string]stack.GRPCTarget{}
		}
		s.GRPCClients[key] = t
	}
}

func stackWizard(m *stack.Manifest, in io.Reader, out io.Writer) error {
	p := stackPrompts{reader: bufio.NewReader(in), output: out}
	m.Backends = map[string]stack.Backend{}
	mode := p.ask("HTTP gateway (none/managed/external)", "none")
	if mode != "none" {
		g := &stack.Gateway{Mode: mode}
		if mode == "external" {
			g.BaseURL = p.ask("Gateway URL", "")
		} else {
			g.Listen = p.ask("Gateway listen", "127.0.0.1:8080")
		}
		g.RoutesFrom.Type = p.ask("Route source (file/etcd)", "file")
		if g.RoutesFrom.Type == "etcd" {
			g.RoutesFrom.Backend = p.backend(m, "routes")
			g.RoutesFrom.Key = p.ask("Route key", "/"+m.Name+"/routes")
		}
		g.Discovery = p.ask("Upstreams (static/registry)", "static")
		if g.Discovery == "registry" {
			m.Registry = &stack.Registry{HTTP: &stack.RegistryBinding{Backend: p.backend(m, "HTTP discovery"), Prefix: p.ask("HTTP registry prefix", "/"+m.Name+"/http")}}
		}
		if mode == "external" && g.Discovery == "registry" {
			m.Network = &stack.Network{External: p.ask("Docker network shared with the gateway", "")}
			g.Pools = map[string]string{}
			for {
				service := p.ask("Assigned HTTP pool (app.name, empty to finish)", "")
				if service == "" {
					break
				}
				g.Pools[service] = p.ask("Pool policy (dedicated/join)", "dedicated")
			}
		}
		m.Gateway = g
	}
	if p.ask("Enable gRPC discovery? (yes/no)", "no") == "yes" {
		if m.Registry == nil {
			m.Registry = &stack.Registry{}
		}
		m.Registry.GRPC = &stack.RegistryBinding{Backend: p.backend(m, "gRPC discovery"), Prefix: p.ask("gRPC registry prefix", "/"+m.Name+"/grpc")}
	}
	if p.ask("Enable remote configuration? (yes/no)", "no") == "yes" {
		m.ConfigCenter = &stack.ConfigCenter{Backend: p.backend(m, "configuration"), KeyPrefix: p.ask("Configuration key prefix", "/"+m.Name+"/config")}
	}
	if p.err != nil {
		return p.err
	}
	if err := m.Validate(); err != nil {
		return err
	}
	_, err := fmt.Fprint(out, (stack.Plan{Manifest: *m}).String())
	return err
}
