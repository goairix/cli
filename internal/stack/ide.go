package stack

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/xml"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
)

// IDEResult describes the IDE debug configuration files written for a workspace.
type IDEResult struct {
	Target   string   `json:"target"`
	Files    []string `json:"files"`
	Services []string `json:"services"`
}

// GenerateIDEConfigs generates or updates VS Code (.vscode/launch.json, .vscode/settings.json)
// and/or GoLand (.run/goairix-*.run.xml, .idea/workspace.xml) debug and Go SDK configurations
// for every checked-out service and managed gateway in the workspace.
func GenerateIDEConfigs(root, target string) (IDEResult, error) {
	target = strings.ToLower(strings.TrimSpace(target))
	switch target {
	case "vscode", "goland", "all":
	default:
		return IDEResult{}, locale.Errorf("unsupported IDE target %q (choose vscode, goland, or all)", "不支持的 IDE 目标 %q（可选：vscode、goland 或 all）", target)
	}
	root, err := checkStackDirectory(root)
	if err != nil {
		return IDEResult{}, err
	}
	m, err := Load(root)
	if err != nil {
		return IDEResult{}, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return IDEResult{}, err
	}
	ports, err := ResolvePorts(root, m, plan.Services, true)
	if err != nil {
		return IDEResult{}, err
	}

	// Resolve workspace Go SDK (read-only) so IDE settings pin GOROOT and GOTOOLCHAIN
	// and never get hijacked by an older global `go env` GOTOOLCHAIN setting.
	goCtx, cancelGo := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancelGo()
	activeGoRoot := ""
	goToolchain := m.EffectiveGoVersion()
	if goStatus, gerr := CollectWorkspaceGoStatus(goCtx, root); gerr == nil && goStatus.Ready && goStatus.ActiveRoot != "" {
		activeGoRoot = goStatus.ActiveRoot
		if canon, cerr := canonicalPath(activeGoRoot); cerr == nil {
			activeGoRoot = canon
		}
		goToolchain = "local"
	}

	applyToolchainEnv := func(env map[string]string) map[string]string {
		if env == nil {
			env = map[string]string{}
		}
		env["GOTOOLCHAIN"] = goToolchain
		return env
	}

	type debugEntry struct {
		alias      string
		workDir    string
		programDir string
		configPath string
		env        map[string]string
	}
	var entries []debugEntry
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		cfgPath, _, err := writeServiceRuntimeConfig(root, plan, s, ports)
		if err != nil {
			return IDEResult{}, err
		}
		env, err := loadServiceEnvMap(root, m, s, ports)
		if err != nil {
			return IDEResult{}, err
		}
		entries = append(entries, debugEntry{
			alias:      s.Alias,
			workDir:    s.Path,
			programDir: s.Path,
			configPath: cfgPath,
			env:        applyToolchainEnv(env),
		})
	}
	if m.GatewayEnabled() && plan.Gateway != nil && !plan.Gateway.PendingClone {
		cfgPath, _, err := writeGatewayRuntimeConfig(root, plan, ports)
		if err != nil {
			return IDEResult{}, err
		}
		entries = append(entries, debugEntry{
			alias:      "gateway",
			workDir:    plan.Gateway.Path,
			programDir: filepath.Join(plan.Gateway.Path, "cmd", "gateway"),
			configPath: cfgPath,
			env:        applyToolchainEnv(gatewayProcessEnv(root, m, ports)),
		})
	}
	if len(entries) == 0 {
		return IDEResult{}, locale.Errorf("no checked-out services or gateway found in workspace", "工作区中没有已检出的服务或托管网关")
	}

	res := IDEResult{Target: target}
	for _, e := range entries {
		res.Services = append(res.Services, e.alias)
	}

	workspacePath := func(abs, placeholder string) string {
		if rel, err := filepath.Rel(root, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			if rel == "." {
				return placeholder
			}
			return placeholder + "/" + filepath.ToSlash(rel)
		}
		return abs
	}

	if target == "vscode" || target == "all" {
		launchPath := filepath.Join(root, ".vscode", "launch.json")
		if err := os.MkdirAll(filepath.Dir(launchPath), 0755); err != nil {
			return IDEResult{}, err
		}
		doc := map[string]any{
			"version":        "0.2.0",
			"configurations": []any{},
		}
		var preserved []any
		if raw, err := os.ReadFile(launchPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
			var existing map[string]any
			if jerr := json.Unmarshal(stripJSONLineComments(raw), &existing); jerr == nil {
				doc = existing
				if list, ok := existing["configurations"].([]any); ok {
					for _, item := range list {
						if obj, ok := item.(map[string]any); ok {
							if name, _ := obj["name"].(string); strings.HasPrefix(name, "goairix: ") {
								continue
							}
						}
						preserved = append(preserved, item)
					}
				}
			}
		} else if err != nil && !errors.Is(err, os.ErrNotExist) {
			return IDEResult{}, err
		}
		if _, ok := doc["version"]; !ok {
			doc["version"] = "0.2.0"
		}
		configs := make([]any, 0, len(preserved)+len(entries))
		configs = append(configs, preserved...)
		for _, e := range entries {
			cfg := map[string]any{
				"name":    "goairix: " + e.alias,
				"type":    "go",
				"request": "launch",
				"mode":    "auto",
				"program": workspacePath(e.programDir, "${workspaceFolder}"),
				"cwd":     workspacePath(e.workDir, "${workspaceFolder}"),
				"args":    []string{"-config", workspacePath(e.configPath, "${workspaceFolder}")},
				"env":     e.env,
			}
			configs = append(configs, cfg)
		}
		doc["configurations"] = configs
		out, err := json.MarshalIndent(doc, "", "  ")
		if err != nil {
			return IDEResult{}, err
		}
		if err := os.WriteFile(launchPath, append(out, '\n'), 0644); err != nil {
			return IDEResult{}, err
		}
		if err := ensureWorkspaceGitignore(root, ".vscode/"); err != nil {
			return IDEResult{}, err
		}
		res.Files = append(res.Files, filepath.ToSlash(filepath.Join(".vscode", "launch.json")))
		if err := syncVSCodeSettings(root, activeGoRoot, goToolchain, m.GoProxy, workspacePath); err != nil {
			return IDEResult{}, err
		}
		res.Files = append(res.Files, filepath.ToSlash(filepath.Join(".vscode", "settings.json")))
	}

	if target == "goland" || target == "all" {
		runDir := filepath.Join(root, ".run")
		if err := os.MkdirAll(runDir, 0755); err != nil {
			return IDEResult{}, err
		}
		expectedFiles := map[string]bool{}
		golandModule := filepath.Base(root)
		if golandModule == "" || golandModule == "." || golandModule == string(filepath.Separator) {
			golandModule = m.Name
		}
		for _, e := range entries {
			fileName := fmt.Sprintf("goairix-%s.run.xml", e.alias)
			expectedFiles[fileName] = true
			xmlBytes, err := renderGoLandRunXML(golandModule, e.alias, workspacePath(e.workDir, "$PROJECT_DIR$"), workspacePath(e.programDir, "$PROJECT_DIR$"), e.configPath, e.env)
			if err != nil {
				return IDEResult{}, err
			}
			if err := os.WriteFile(filepath.Join(runDir, fileName), xmlBytes, 0644); err != nil {
				return IDEResult{}, err
			}
			res.Files = append(res.Files, filepath.ToSlash(filepath.Join(".run", fileName)))
		}
		// Clean up stale goairix-*.run.xml files while leaving user-managed run configs untouched.
		if dirEntries, err := os.ReadDir(runDir); err == nil {
			for _, de := range dirEntries {
				name := de.Name()
				if strings.HasPrefix(name, "goairix-") && strings.HasSuffix(name, ".run.xml") && !expectedFiles[name] {
					_ = os.Remove(filepath.Join(runDir, name))
				}
			}
		}
		if err := syncGoLandWorkspaceXML(root, activeGoRoot, goToolchain, m.GoProxy); err != nil {
			return IDEResult{}, err
		}
		res.Files = append(res.Files, filepath.ToSlash(filepath.Join(".idea", "workspace.xml")))
		if wroteVcs, err := syncGoLandVcsXML(root, plan); err != nil {
			return IDEResult{}, err
		} else if wroteVcs {
			res.Files = append(res.Files, filepath.ToSlash(filepath.Join(".idea", "vcs.xml")))
		}
		for _, e := range entries {
			if SameCleanPath(e.workDir, root) {
				continue
			}
			if err := syncGoLandWorkspaceXML(e.workDir, activeGoRoot, goToolchain, m.GoProxy); err != nil {
				return IDEResult{}, err
			}
			if rel, err := filepath.Rel(root, filepath.Join(e.workDir, ".idea", "workspace.xml")); err == nil {
				res.Files = append(res.Files, filepath.ToSlash(rel))
			}
		}
		if err := ensureWorkspaceGitignore(root, ".run/", ".idea/"); err != nil {
			return IDEResult{}, err
		}
	}

	slices.Sort(res.Files)
	return res, nil
}

// OpenIDE launches GoLand and/or VS Code on the workspace root directory.
func OpenIDE(ctx context.Context, root, target string) error {
	root, err := checkStackDirectory(root)
	if err != nil {
		return err
	}
	target = strings.ToLower(strings.TrimSpace(target))
	switch target {
	case "goland":
		return launchGoLand(ctx, root)
	case "vscode":
		return launchVSCode(ctx, root)
	case "all":
		errGL := launchGoLand(ctx, root)
		errVS := launchVSCode(ctx, root)
		if errGL != nil && errVS != nil {
			return errors.Join(errGL, errVS)
		}
		return nil
	default:
		return locale.Errorf("unsupported IDE target %q (choose vscode, goland, or all)", "不支持的 IDE 目标 %q（可选：vscode、goland 或 all）", target)
	}
}

func startIDECommand(ctx context.Context, bin, root string) error {
	if runtime.GOOS == "windows" {
		ext := strings.ToLower(filepath.Ext(bin))
		if ext == ".cmd" || ext == ".bat" {
			return exec.CommandContext(ctx, "cmd", "/c", bin, root).Start()
		}
	}
	return exec.CommandContext(ctx, bin, root).Start()
}

func launchGoLand(ctx context.Context, root string) error {
	for _, name := range []string{"goland", "goland64.exe", "goland.cmd", "goland.bat", "goland.sh"} {
		if bin, err := exec.LookPath(name); err == nil {
			return startIDECommand(ctx, bin, root)
		}
	}
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "open", "-a", "GoLand", root).Start()
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			for _, cand := range []string{
				filepath.Join(localAppData, "JetBrains", "Toolbox", "scripts", "goland.cmd"),
				filepath.Join(localAppData, "Programs", "GoLand", "bin", "goland64.exe"),
			} {
				if _, err := os.Stat(cand); err == nil {
					return startIDECommand(ctx, cand, root)
				}
			}
		}
	}
	return locale.Errorf("GoLand command not found in PATH; open %s manually in GoLand", "PATH 中未找到 GoLand 命令，请在 GoLand 中手动打开目录 %s", root)
}

func launchVSCode(ctx context.Context, root string) error {
	for _, name := range []string{"code", "code.cmd"} {
		if bin, err := exec.LookPath(name); err == nil {
			return startIDECommand(ctx, bin, root)
		}
	}
	if runtime.GOOS == "darwin" {
		return exec.CommandContext(ctx, "open", "-a", "Visual Studio Code", root).Start()
	}
	if runtime.GOOS == "windows" {
		if localAppData := os.Getenv("LOCALAPPDATA"); localAppData != "" {
			cand := filepath.Join(localAppData, "Programs", "Microsoft VS Code", "bin", "code.cmd")
			if _, err := os.Stat(cand); err == nil {
				return startIDECommand(ctx, cand, root)
			}
		}
	}
	return locale.Errorf("VS Code `code` command not found in PATH; open %s manually in VS Code", "PATH 中未找到 VS Code `code` 命令，请在 VS Code 中手动打开目录 %s", root)
}

func ensureWorkspaceGitignore(root string, patterns ...string) error {
	p := filepath.Join(root, ".gitignore")
	raw, err := os.ReadFile(p)
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	existing := map[string]bool{}
	for line := range strings.SplitSeq(string(raw), "\n") {
		existing[strings.TrimSpace(line)] = true
	}
	var toAdd []string
	for _, pat := range patterns {
		if existing[pat] || existing["/"+pat] {
			continue
		}
		toAdd = append(toAdd, pat)
	}
	if len(toAdd) == 0 {
		return nil
	}
	var buf bytes.Buffer
	buf.Write(raw)
	if len(raw) > 0 && raw[len(raw)-1] != '\n' {
		buf.WriteByte('\n')
	}
	for _, pat := range toAdd {
		buf.WriteString(pat)
		buf.WriteByte('\n')
	}
	return os.WriteFile(p, buf.Bytes(), 0644)
}

type golandComponent struct {
	XMLName       xml.Name            `xml:"component"`
	Name          string              `xml:"name,attr"`
	Configuration golandConfiguration `xml:"configuration"`
}

type golandConfiguration struct {
	Default     string         `xml:"default,attr"`
	Name        string         `xml:"name,attr"`
	Type        string         `xml:"type,attr"`
	FactoryName string         `xml:"factoryName,attr"`
	Module      golandNameAttr `xml:"module"`
	WorkDir     golandValAttr  `xml:"working_directory"`
	Parameters  golandValAttr  `xml:"parameters"`
	Envs        golandEnvs     `xml:"envs"`
	Kind        golandValAttr  `xml:"kind"`
	Directory   golandValAttr  `xml:"directory"`
	Method      golandMethod   `xml:"method"`
}

type golandNameAttr struct {
	Name string `xml:"name,attr"`
}

type golandValAttr struct {
	Value string `xml:"value,attr"`
}

type golandEnvs struct {
	Items []golandEnv `xml:"env"`
}

type golandEnv struct {
	Name  string `xml:"name,attr"`
	Value string `xml:"value,attr"`
}

type golandMethod struct {
	V string `xml:"v,attr"`
}

func formatGoLandConfigParam(cfgPath string) string {
	// GoLand does not expand IntelliJ XML path macros ($PROJECT_DIR$) inside <parameters>,
	// and its argument splitter treats backslashes as escapes on Windows. Pass a clean
	// slash-normalized absolute path (machine-local; .run/ is gitignored) and quote only
	// when needed.
	p := filepath.ToSlash(cfgPath)
	if strings.ContainsAny(p, " \t\"'") {
		return fmt.Sprintf(`-config "%s"`, strings.ReplaceAll(p, `"`, `\"`))
	}
	return "-config " + p
}

func renderGoLandRunXML(moduleName, alias, workDir, programDir, cfgPath string, env map[string]string) ([]byte, error) {
	envKeys := make([]string, 0, len(env))
	for k := range env {
		envKeys = append(envKeys, k)
	}
	slices.Sort(envKeys)
	items := make([]golandEnv, 0, len(envKeys))
	for _, k := range envKeys {
		items = append(items, golandEnv{Name: k, Value: env[k]})
	}
	doc := golandComponent{
		Name: "ProjectRunConfigurationManager",
		Configuration: golandConfiguration{
			Default:     "false",
			Name:        "goairix: " + alias,
			Type:        "GoApplicationRunConfiguration",
			FactoryName: "Go Application",
			Module:      golandNameAttr{Name: moduleName},
			WorkDir:     golandValAttr{Value: workDir},
			Parameters:  golandValAttr{Value: formatGoLandConfigParam(cfgPath)},
			Envs:        golandEnvs{Items: items},
			Kind:        golandValAttr{Value: "DIRECTORY"},
			Directory:   golandValAttr{Value: programDir},
			Method:      golandMethod{V: "2"},
		},
	}
	out, err := xml.MarshalIndent(doc, "", "  ")
	if err != nil {
		return nil, err
	}
	return append(out, '\n'), nil
}

// stripJSONLineComments removes simple full-line // comments used in VS Code JSONC files.
func stripJSONLineComments(raw []byte) []byte {
	var out bytes.Buffer
	for line := range strings.SplitSeq(string(raw), "\n") {
		if strings.HasPrefix(strings.TrimSpace(line), "//") {
			continue
		}
		out.WriteString(line)
		out.WriteByte('\n')
	}
	return out.Bytes()
}

func syncVSCodeSettings(root, activeGoRoot, goToolchain, goProxy string, workspacePath func(abs, placeholder string) string) error {
	settingsPath := filepath.Join(root, ".vscode", "settings.json")
	if err := os.MkdirAll(filepath.Dir(settingsPath), 0755); err != nil {
		return err
	}
	doc := map[string]any{}
	if raw, err := os.ReadFile(settingsPath); err == nil && len(bytes.TrimSpace(raw)) > 0 {
		var existing map[string]any
		if jerr := json.Unmarshal(stripJSONLineComments(raw), &existing); jerr == nil && existing != nil {
			doc = existing
		}
	} else if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if activeGoRoot != "" {
		doc["go.goroot"] = filepath.ToSlash(workspacePath(activeGoRoot, "${workspaceFolder}"))
	}
	toolsEnv := map[string]any{}
	if existingEnv, ok := doc["go.toolsEnvVars"].(map[string]any); ok {
		for k, v := range existingEnv {
			toolsEnv[k] = v
		}
	}
	if goToolchain != "" {
		toolsEnv["GOTOOLCHAIN"] = goToolchain
	}
	if goProxy != "" {
		toolsEnv["GOPROXY"] = goProxy
	}
	if len(toolsEnv) > 0 {
		doc["go.toolsEnvVars"] = toolsEnv
	}
	out, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(settingsPath, append(out, '\n'), 0644)
}

var (
	golandGoRootCompRe = regexp.MustCompile(`(?s)<component\s+name="GOROOT"(?:\s+[a-zA-Z0-9_:-]+="[^"]*")*\s*(?:/>|>.*?</component>)`)
	golandVgoCompRe    = regexp.MustCompile(`(?s)<component\s+name="VgoProject"(?:\s+[a-zA-Z0-9_:-]+="[^"]*")*\s*(?:/>|>.*?</component>)`)
	golandVgoEntryRe   = regexp.MustCompile(`<entry\s+key="([^"]*)"\s+value="([^"]*)"\s*/?>`)
)

func golandFileURL(root, abs string) string {
	if rel, err := filepath.Rel(root, abs); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
		if rel == "." {
			return "file://$PROJECT_DIR$"
		}
		return "file://$PROJECT_DIR$/" + filepath.ToSlash(rel)
	}
	slash := filepath.ToSlash(abs)
	if strings.HasPrefix(slash, "/") {
		return "file://" + slash
	}
	return "file:///" + slash
}

func escapeXMLAttr(s string) string {
	var buf bytes.Buffer
	_ = xml.EscapeText(&buf, []byte(s))
	return buf.String()
}

func renderGoLandVgoComponent(entries map[string]string) string {
	envKeys := make([]string, 0, len(entries))
	for k := range entries {
		envKeys = append(envKeys, k)
	}
	slices.Sort(envKeys)
	var sb strings.Builder
	sb.WriteString("<component name=\"VgoProject\">\n")
	sb.WriteString("    <environment>\n")
	sb.WriteString("      <map>\n")
	for _, k := range envKeys {
		fmt.Fprintf(&sb, "        <entry key=\"%s\" value=\"%s\" />\n", escapeXMLAttr(k), escapeXMLAttr(entries[k]))
	}
	sb.WriteString("      </map>\n")
	sb.WriteString("    </environment>\n")
	sb.WriteString("  </component>")
	return sb.String()
}

// syncGoLandWorkspaceXML updates or creates .idea/workspace.xml with GoLand's GOROOT and
// VgoProject (Go Modules environment) components while preserving all other IDE state untouched.
func syncGoLandWorkspaceXML(root, activeGoRoot, goToolchain, goProxy string) error {
	wsPath := filepath.Join(root, ".idea", "workspace.xml")
	if err := os.MkdirAll(filepath.Dir(wsPath), 0755); err != nil {
		return err
	}
	var goRootTag string
	if activeGoRoot != "" {
		goRootTag = fmt.Sprintf(`<component name="GOROOT" url="%s" />`, escapeXMLAttr(golandFileURL(root, activeGoRoot)))
	}

	raw, err := os.ReadFile(wsPath)
	if errors.Is(err, os.ErrNotExist) || len(bytes.TrimSpace(raw)) == 0 {
		vgoEntries := map[string]string{}
		if goToolchain != "" {
			vgoEntries["GOTOOLCHAIN"] = goToolchain
		}
		if goProxy != "" {
			vgoEntries["GOPROXY"] = goProxy
		}
		var sb strings.Builder
		sb.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
		sb.WriteString("<project version=\"4\">\n")
		if goRootTag != "" {
			sb.WriteString("  " + goRootTag + "\n")
		}
		if len(vgoEntries) > 0 {
			sb.WriteString("  " + renderGoLandVgoComponent(vgoEntries) + "\n")
		}
		sb.WriteString("</project>\n")
		return os.WriteFile(wsPath, []byte(sb.String()), 0644)
	}
	if err != nil {
		return err
	}

	content := string(raw)
	if goRootTag != "" {
		if golandGoRootCompRe.MatchString(content) {
			content = golandGoRootCompRe.ReplaceAllStringFunc(content, func(string) string { return goRootTag })
		} else if idx := strings.LastIndex(content, "</project>"); idx >= 0 {
			content = content[:idx] + "  " + goRootTag + "\n" + content[idx:]
		}
	}

	vgoEntries := map[string]string{}
	if existingVgo := golandVgoCompRe.FindString(content); existingVgo != "" {
		for _, m := range golandVgoEntryRe.FindAllStringSubmatch(existingVgo, -1) {
			if len(m) == 3 {
				vgoEntries[m[1]] = m[2]
			}
		}
	}
	if goToolchain != "" {
		vgoEntries["GOTOOLCHAIN"] = goToolchain
	}
	if goProxy != "" {
		vgoEntries["GOPROXY"] = goProxy
	}
	if len(vgoEntries) > 0 {
		vgoTag := renderGoLandVgoComponent(vgoEntries)
		if golandVgoCompRe.MatchString(content) {
			content = golandVgoCompRe.ReplaceAllStringFunc(content, func(string) string { return vgoTag })
		} else if idx := strings.LastIndex(content, "</project>"); idx >= 0 {
			content = content[:idx] + "  " + vgoTag + "\n" + content[idx:]
		}
	}
	return os.WriteFile(wsPath, []byte(content), 0644)
}

var golandVcsMappingRe = regexp.MustCompile(`<mapping\s+directory="([^"]*)"\s+vcs="([^"]*)"\s*/?>`)

// syncGoLandVcsXML registers the workspace root (if a git repo) plus every checked-out
// gateway and service git repo in .idea/vcs.xml so GoLand shows Git branch badges instead of
// marking gitignored sub-repositories as ignored folders.
func syncGoLandVcsXML(root string, plan WorkspacePlan) (bool, error) {
	vcsPath := filepath.Join(root, ".idea", "vcs.xml")
	mappings := map[string]string{}
	if raw, err := os.ReadFile(vcsPath); err == nil {
		for _, m := range golandVcsMappingRe.FindAllStringSubmatch(string(raw), -1) {
			if len(m) == 3 {
				mappings[m[1]] = m[2]
			}
		}
	} else if !errors.Is(err, os.ErrNotExist) {
		return false, err
	}

	hasGit := func(dir string) bool {
		_, err := os.Stat(filepath.Join(dir, ".git"))
		return err == nil
	}
	addGitDir := func(dir string) {
		if !hasGit(dir) {
			return
		}
		if SameCleanPath(dir, root) {
			if _, exists := mappings[""]; !exists {
				mappings[""] = "Git"
			}
			return
		}
		if rel, err := filepath.Rel(root, dir); err == nil && rel != "" && !strings.HasPrefix(rel, "..") {
			key := "$PROJECT_DIR$/" + filepath.ToSlash(rel)
			mappings[key] = "Git"
		}
	}

	addGitDir(root)
	if plan.Gateway != nil && !plan.Gateway.PendingClone {
		addGitDir(plan.Gateway.Path)
	}
	for _, s := range plan.Services {
		if s.PendingClone {
			continue
		}
		addGitDir(s.Path)
	}
	if len(mappings) == 0 {
		return false, nil
	}

	if err := os.MkdirAll(filepath.Dir(vcsPath), 0755); err != nil {
		return false, err
	}
	dirs := make([]string, 0, len(mappings))
	for d := range mappings {
		dirs = append(dirs, d)
	}
	slices.Sort(dirs)

	var sb strings.Builder
	sb.WriteString("<?xml version=\"1.0\" encoding=\"UTF-8\"?>\n")
	sb.WriteString("<project version=\"4\">\n")
	sb.WriteString("  <component name=\"VcsDirectoryMappings\">\n")
	for _, d := range dirs {
		fmt.Fprintf(&sb, "    <mapping directory=\"%s\" vcs=\"%s\" />\n", escapeXMLAttr(d), escapeXMLAttr(mappings[d]))
	}
	sb.WriteString("  </component>\n")
	sb.WriteString("</project>\n")
	if err := os.WriteFile(vcsPath, []byte(sb.String()), 0644); err != nil {
		return false, err
	}
	return true, nil
}

// RefreshExistingIDEConfigs silently refreshes GoLand (.idea/vcs.xml, .run/, .idea/workspace.xml)
// and/or VS Code (.vscode/) configs when those IDE directories already exist in the workspace,
// so newly added/cloned services or gateway immediately get Git root mappings and debug configs.
func RefreshExistingIDEConfigs(root string) {
	if strings.TrimSpace(root) == "" {
		return
	}
	hasDir := func(name string) bool {
		info, err := os.Stat(filepath.Join(root, name))
		return err == nil && info.IsDir()
	}
	hasGoLand := hasDir(".idea") || hasDir(".run")
	hasVSCode := hasDir(".vscode")
	if hasGoLand && hasVSCode {
		_, _ = GenerateIDEConfigs(root, "all")
	} else if hasGoLand {
		_, _ = GenerateIDEConfigs(root, "goland")
	} else if hasVSCode {
		_, _ = GenerateIDEConfigs(root, "vscode")
	}
}
