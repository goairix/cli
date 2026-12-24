package scaffold

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"strings"

	"golang.org/x/mod/modfile"
	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
)

// AdoptOptions configures onboarding an existing Goairix-compatible service via `goairix adopt`.
type AdoptOptions struct {
	Name         string
	Components   []string
	InstallSkill bool
	Force        bool
}

// AdoptReport describes the detected metadata, capabilities, and warnings for an adopted service.
type AdoptReport struct {
	Name               string   `json:"name"`
	Path               string   `json:"path"`
	Module             string   `json:"module"`
	Mode               string   `json:"mode"`
	ConfigFile         string   `json:"config_file"`
	AppName            string   `json:"app_name,omitempty"`
	Components         []string `json:"components"`
	SupportsConfigFlag bool     `json:"supports_config_flag"`
	SupportsConfigEnv  bool     `json:"supports_config_env"`
	HasWire            bool     `json:"has_wire"`
	HasDDDLayout       bool     `json:"has_ddd_layout"`
	HasDockerfile      bool     `json:"has_dockerfile"`
	HasGolangci        bool     `json:"has_golangci"`
	SkillInstalled     bool     `json:"skill_installed,omitempty"`
	DryRun             bool     `json:"dry_run,omitempty"`
	Warnings           []string `json:"warnings,omitempty"`
}

// AdoptPlan holds the validated .goairix.yaml record and diagnostics ready to apply.
type AdoptPlan struct {
	Root    string
	Project Project
	Record  []byte
	Report  AdoptReport
}

// PlanAdopt inspects an existing Goairix service repository and prepares an adopted .goairix.yaml record.
func PlanAdopt(root string, opts AdoptOptions) (AdoptPlan, error) {
	abs, err := filepath.Abs(root)
	if err != nil {
		return AdoptPlan{}, err
	}
	canonical, err := filepath.EvalSymlinks(abs)
	if err != nil {
		return AdoptPlan{}, err
	}
	dir, err := os.OpenRoot(canonical)
	if err != nil {
		return AdoptPlan{}, err
	}
	defer func() { _ = dir.Close() }()

	if rec, err := readState(dir, recordPath); err != nil {
		return AdoptPlan{}, err
	} else if rec.Present {
		existing, readErr := ReadProject(dir)
		if readErr == nil && !existing.IsAdopted() {
			return AdoptPlan{}, locale.Errorf(
				"%s already exists as a managed project; refusing to downgrade to adopted mode",
				"%s 已作为标准托管项目存在，禁止覆盖为存量纳管模式",
				recordPath,
			)
		}
		if !opts.Force {
			return AdoptPlan{}, locale.Errorf(
				"%s already exists; pass --force to refresh the adopted record",
				"%s 已存在，如需重新探测并覆盖请传入 --force",
				recordPath,
			)
		}
	}

	modState, err := readState(dir, "go.mod")
	if err != nil {
		return AdoptPlan{}, err
	}
	if !modState.Present {
		return AdoptPlan{}, locale.Errorf("go.mod is missing in %s", "%s 中缺少 go.mod", canonical)
	}
	modPath := strings.TrimSpace(modfile.ModulePath(modState.Data))
	if modPath == "" {
		return AdoptPlan{}, locale.Errorf("go.mod is missing a module declaration", "go.mod 缺少 module 声明")
	}

	const configRel = "configs/config.yaml"
	cfgState, err := readState(dir, configRel)
	if err != nil {
		return AdoptPlan{}, err
	}
	if !cfgState.Present {
		return AdoptPlan{}, locale.Errorf(
			"%s is missing: goairix adopt requires a service with %s",
			"缺少 %s：goairix adopt 需要包含 %s 的服务目录",
			configRel, configRel,
		)
	}
	doc, err := decodeYAMLMapping(cfgState.Data)
	if err != nil {
		return AdoptPlan{}, fmt.Errorf("%s: %w", configRel, err)
	}

	appName, _ := yamlAt(doc, "app.name").(string)
	appName = strings.TrimSpace(appName)

	name := strings.TrimSpace(opts.Name)
	if name == "" {
		if candidate := normalizeAdoptName(filepath.Base(canonical)); validName.MatchString(candidate) {
			name = candidate
		} else if candidate := normalizeAdoptName(appName); validName.MatchString(candidate) {
			name = candidate
		} else {
			return AdoptPlan{}, locale.Errorf(
				"could not infer a valid project name from directory %q or app.name %q; pass --name <name>",
				"无法从目录 %q 或 app.name %q 推断有效项目名，请通过 --name <名称> 显式指定",
				filepath.Base(canonical), appName,
			)
		}
	}

	supportsConfigFlag := detectConfigFlag(canonical)
	supportsConfigEnv := detectConfigCenterEnv(canonical)
	hasWire := fileExistsRegular(dir, "internal/di/wire.go")
	hasDDDLayout := dirExists(dir, "internal/domain") &&
		dirExists(dir, "internal/application") &&
		dirExists(dir, "internal/infrastructure") &&
		dirExists(dir, "internal/interfaces")
	hasDockerfile := fileExistsRegular(dir, "Dockerfile")
	hasGolangci := fileExistsRegular(dir, ".golangci.yml")

	pack, err := EmbeddedPack()
	if err != nil {
		return AdoptPlan{}, err
	}

	var components []string
	if len(opts.Components) > 0 {
		components, err = pack.Catalog.Resolve(nil, opts.Components)
		if err != nil {
			return AdoptPlan{}, err
		}
	} else {
		detected := detectAdoptComponents(doc, supportsConfigEnv)
		components, err = pack.Catalog.Resolve(nil, detected)
		if err != nil {
			return AdoptPlan{}, locale.Errorf(
				"auto-detected components (%s) could not be resolved: %w (pass --components explicitly)",
				"自动探测到的组件（%s）无法解析：%w（请通过 --components 显式指定）",
				strings.Join(detected, ", "), err,
			)
		}
	}

	proj := Project{
		SchemaVersion: 1,
		CLIVersion:    Version,
		Mode:          ModeAdopted,
		Name:          name,
		Module:        modPath,
		Components:    components,
	}
	if err := proj.Validate(); err != nil {
		return AdoptPlan{}, err
	}

	var recBuf bytes.Buffer
	enc := yaml.NewEncoder(&recBuf)
	enc.SetIndent(2)
	if err := enc.Encode(proj); err != nil {
		return AdoptPlan{}, err
	}
	if err := enc.Close(); err != nil {
		return AdoptPlan{}, err
	}

	var warnings []string
	if appName == "" {
		warnings = append(warnings, "configs/config.yaml is missing app.name (required by goairix stack)")
	} else if appName != name {
		warnings = append(warnings, fmt.Sprintf("configs/config.yaml app.name (%q) differs from project name (%q); ensure app.name is unique across workspace services", appName, name))
	}
	if !supportsConfigFlag && supportsConfigEnv {
		warnings = append(warnings, "cmd/ does not parse a -config flag, but CONFIG_CENTER_TYPE is supported; use configMode: etcd in goairix.stack.yaml or add -config flag for local mode")
	} else if !supportsConfigFlag && !supportsConfigEnv {
		warnings = append(warnings, "neither -config flag nor CONFIG_CENTER_TYPE was detected; stack config synthesis will rely on process environment overrides")
	}
	if !hasDDDLayout {
		warnings = append(warnings, "standard DDD directories (internal/{domain,application,infrastructure,interfaces}) are incomplete; goairix check will inspect present layers only")
	}

	report := AdoptReport{
		Name:               proj.Name,
		Path:               canonical,
		Module:             proj.Module,
		Mode:               ModeAdopted,
		ConfigFile:         configRel,
		AppName:            appName,
		Components:         components,
		SupportsConfigFlag: supportsConfigFlag,
		SupportsConfigEnv:  supportsConfigEnv,
		HasWire:            hasWire,
		HasDDDLayout:       hasDDDLayout,
		HasDockerfile:      hasDockerfile,
		HasGolangci:        hasGolangci,
		Warnings:           warnings,
	}
	return AdoptPlan{
		Root:    canonical,
		Project: proj,
		Record:  recBuf.Bytes(),
		Report:  report,
	}, nil
}

// ApplyAdopt writes the adopted .goairix.yaml record (and optionally installs the project AI skill).
func ApplyAdopt(ctx context.Context, plan AdoptPlan, installSkill bool) (AdoptReport, error) {
	if err := ctx.Err(); err != nil {
		return AdoptReport{}, err
	}
	report := plan.Report
	err := WithDirectoryLock(ctx, plan.Root, func(r *os.Root) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		if rec, err := readState(r, recordPath); err != nil {
			return err
		} else if rec.Present {
			if existing, readErr := ReadProject(r); readErr == nil && !existing.IsAdopted() {
				return locale.Errorf(
					"%s already exists as a managed project; refusing to downgrade to adopted mode",
					"%s 已作为标准托管项目存在，禁止覆盖为存量纳管模式",
					recordPath,
				)
			}
		}
		if err := r.WriteFile(recordPath, plan.Record, 0644); err != nil {
			return err
		}
		if installSkill {
			if err := InstallSkillWithOptions(r, true); err != nil {
				return err
			}
			report.SkillInstalled = true
		}
		return nil
	})
	if err != nil {
		return AdoptReport{}, err
	}
	return report, nil
}

func decodeYAMLMapping(b []byte) (map[string]any, error) {
	var doc map[string]any
	d := yaml.NewDecoder(bytes.NewReader(b))
	if err := d.Decode(&doc); err != nil {
		return nil, err
	}
	var trailing any
	if err := d.Decode(&trailing); !errors.Is(err, io.EOF) || doc == nil {
		return nil, errors.New("expected one YAML mapping")
	}
	return doc, nil
}

func yamlAt(doc map[string]any, keyPath string) any {
	var v any = doc
	for _, key := range strings.Split(keyPath, ".") {
		m, _ := v.(map[string]any)
		v = m[key]
	}
	return v
}

func yamlSectionPresent(doc map[string]any, keyPath string) bool {
	_, ok := yamlAt(doc, keyPath).(map[string]any)
	return ok
}

func yamlEnabled(doc map[string]any, keyPath string, fallback bool) bool {
	if b, ok := yamlAt(doc, keyPath).(bool); ok {
		return b
	}
	return fallback
}

func detectAdoptComponents(doc map[string]any, supportsConfigEnv bool) []string {
	var comps []string
	add := func(c string) { comps = append(comps, c) }

	hasHTTP := yamlSectionPresent(doc, "server.http") && yamlEnabled(doc, "server.http.enabled", true)
	hasGRPCServer := yamlSectionPresent(doc, "server.grpc") && yamlEnabled(doc, "server.grpc.enabled", true)
	hasWS := yamlSectionPresent(doc, "server.websocket") && yamlEnabled(doc, "server.websocket.enabled", true)
	hasHealth := yamlSectionPresent(doc, "server.health") && yamlEnabled(doc, "server.health.enabled", true)

	if hasHTTP {
		add("http")
	}
	if hasGRPCServer {
		add("grpc-server")
	}
	if hasWS {
		add("websocket")
	}
	if hasHealth {
		add("health")
	}
	if yamlSectionPresent(doc, "database") && yamlEnabled(doc, "database.enabled", true) {
		add("database")
	}
	if yamlSectionPresent(doc, "redis") && yamlEnabled(doc, "redis.enabled", true) {
		add("redis")
	}
	hasMQ := yamlSectionPresent(doc, "message_queue") && yamlEnabled(doc, "message_queue.enabled", true)
	if hasMQ {
		add("mq")
	}
	if yamlSectionPresent(doc, "storage") && yamlEnabled(doc, "storage.enabled", true) {
		add("storage")
	}
	if yamlSectionPresent(doc, "config_center") || supportsConfigEnv {
		add("config-center")
	}
	if yamlSectionPresent(doc, "gateway") && hasHTTP {
		add("gateway")
	}
	hasGRPCClient := yamlSectionPresent(doc, "grpc_client")
	hasEtcdGRPC := yamlSectionPresent(doc, "etcd.grpc")
	if !hasGRPCClient && hasEtcdGRPC && !hasGRPCServer {
		// Services with etcd.grpc configured but no gRPC server typically dial peer gRPC services via etcd discovery.
		hasGRPCClient = true
	}
	if hasGRPCClient {
		add("grpc-client")
	}
	if hasEtcdGRPC && (hasGRPCServer || hasGRPCClient) {
		add("registry")
	}
	if yamlSectionPresent(doc, "monitor") {
		add("observability")
	}
	// Fallback entry if all server.* sections were disabled in default config.yaml.
	if !hasHTTP && !hasGRPCServer && !hasWS && !hasHealth && !hasMQ {
		if yamlSectionPresent(doc, "server.http") {
			add("http")
		}
	}
	return comps
}

func normalizeAdoptName(raw string) string {
	s := strings.ToLower(strings.TrimSpace(raw))
	s = strings.ReplaceAll(s, "_", "-")
	var b strings.Builder
	prevHyphen := false
	for _, r := range s {
		switch {
		case (r >= 'a' && r <= 'z') || (r >= '0' && r <= '9'):
			b.WriteRune(r)
			prevHyphen = false
		case r == '-':
			if b.Len() > 0 && !prevHyphen {
				b.WriteByte('-')
				prevHyphen = true
			}
		}
	}
	return strings.TrimRight(b.String(), "-")
}

func detectConfigFlag(root string) bool {
	checkFile := func(p string) bool {
		b, err := os.ReadFile(p)
		if err != nil {
			return false
		}
		txt := string(b)
		if strings.Contains(txt, `flag.String("config"`) {
			return true
		}
		return strings.Contains(txt, `flag.StringVar(`) && strings.Contains(txt, `"config"`)
	}
	if checkFile(filepath.Join(root, "main.go")) {
		return true
	}
	cmdDir := filepath.Join(root, "cmd")
	found := false
	_ = filepath.WalkDir(cmdDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || d.IsDir() || found {
			return nil
		}
		if strings.HasSuffix(d.Name(), ".go") && !strings.HasSuffix(d.Name(), "_test.go") {
			if checkFile(p) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}

func detectConfigCenterEnv(root string) bool {
	internalDir := filepath.Join(root, "internal")
	found := false
	_ = filepath.WalkDir(internalDir, func(p string, d fs.DirEntry, err error) error {
		if err != nil || found {
			return nil
		}
		if d.IsDir() {
			return nil
		}
		if !strings.HasSuffix(d.Name(), ".go") || strings.HasSuffix(d.Name(), "_test.go") {
			return nil
		}
		if filepath.Base(filepath.Dir(p)) != "config" {
			return nil
		}
		b, readErr := os.ReadFile(p)
		if readErr == nil {
			txt := string(b)
			if strings.Contains(txt, "CONFIG_CENTER_TYPE") ||
				strings.Contains(txt, `"github.com/goairix/config"`) ||
				(strings.Contains(txt, "AutomaticEnv") && strings.Contains(txt, `"config_center.type"`)) {
				found = true
				return fs.SkipAll
			}
		}
		return nil
	})
	return found
}

func fileExistsRegular(r *os.Root, rel string) bool {
	info, err := r.Lstat(rel)
	return err == nil && info.Mode().IsRegular()
}

func dirExists(r *os.Root, rel string) bool {
	info, err := r.Lstat(rel)
	return err == nil && info.IsDir()
}
