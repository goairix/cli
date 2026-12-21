package stack

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"runtime"
	"slices"
	"strings"
	"time"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

var (
	platformRe    = regexp.MustCompile(`^[a-z0-9]+/[a-z0-9]+(/[a-z0-9]+)?$`)
	placeholderRe = regexp.MustCompile(`\{([^}]*)\}`)
	imageTagRe    = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]{0,127}$`)
	envVarNameRe  = regexp.MustCompile(`^[A-Za-z_][A-Za-z0-9_]*$`)
	imageBuildNow = time.Now
)

// ImageBuildOptions configures `goairix build` (standalone) and `goairix stack build` (workspace).
type ImageBuildOptions struct {
	Targets        []string          // workspace service aliases (and/or "gateway"); empty = all buildable services
	Image          string            // explicit repository/image override (standalone or single target)
	Registry       string            // overrides workspace image.registry
	Format         string            // overrides workspace image.format
	Tag            string            // overrides tag (literal, preset rule, or {placeholder} template)
	Platforms      []string          // overrides platforms (empty = manifest default or host arch)
	Dockerfile     string            // overrides Dockerfile path relative to service directory
	BuilderImage   string            // overrides BUILDER_IMAGE base image build-arg
	RuntimeImage   string            // overrides RUNTIME_IMAGE base image build-arg
	AlpineMirror   string            // overrides ALPINE_MIRROR apk mirror build-arg
	BuildArgs      map[string]string // extra --build-arg KEY=VAL overrides
	Secrets        []string          // extra BuildKit --secret specs (e.g. id=netrc,src=~/.netrc)
	SSH            []string          // extra BuildKit --ssh specs (e.g. default)
	Push           bool              // push built image(s) to registry
	PushExplicit   bool              // true when user explicitly passed --push or --push=false
	OutputDir      string            // optional directory to export OCI tar archive(s)
	NoCache        bool              // pass --no-cache to docker
	DryRun         bool              // resolve plan and print commands without executing docker
	JSON           bool              // render structured JSON output
}

// ImageBuildTarget describes one planned or completed container image build.
type ImageBuildTarget struct {
	Alias      string            `json:"alias"`
	AppName    string            `json:"app_name,omitempty"`
	Dir        string            `json:"dir"`
	Dockerfile string            `json:"dockerfile"`
	Image      string            `json:"image"`
	Tag        string            `json:"tag"`
	Platforms  []string          `json:"platforms"`
	Push       bool              `json:"push,omitempty"`
	OutputPath string            `json:"output_path,omitempty"`
	BuildArgs  map[string]string `json:"build_args,omitempty"`
	Secrets    []string          `json:"secrets,omitempty"`
	SSH        []string          `json:"ssh,omitempty"`
	Command    []string          `json:"command"`
	Built      bool              `json:"built"`
	DurationMS int64             `json:"duration_ms,omitempty"`
}

// ImageBuildReport summarizes a standalone or workspace image build invocation.
type ImageBuildReport struct {
	Mode      string             `json:"mode"` // service | workspace
	Workspace string             `json:"workspace,omitempty"`
	DryRun    bool               `json:"dry_run,omitempty"`
	Targets   []ImageBuildTarget `json:"targets"`
}

// HostLinuxPlatform returns the default Linux container platform matching the build host's CPU architecture.
func HostLinuxPlatform() string {
	arch := runtime.GOARCH
	if arch == "" {
		arch = "amd64"
	}
	return "linux/" + arch
}

// NormalizeImagePlatforms expands shorthands (amd64, arm64, all, host) and comma-separated lists into canonical os/arch values.
func NormalizeImagePlatforms(raw []string) ([]string, error) {
	var out []string
	seen := map[string]bool{}
	add := func(p string) {
		if !seen[p] {
			seen[p] = true
			out = append(out, p)
		}
	}
	for _, entry := range raw {
		for tok := range strings.SplitSeq(entry, ",") {
			v := strings.ToLower(strings.TrimSpace(tok))
			if v == "" {
				continue
			}
			switch v {
			case "host", "local":
				add(HostLinuxPlatform())
			case "amd64", "x86_64":
				add("linux/amd64")
			case "arm64", "aarch64":
				add("linux/arm64")
			case "all":
				add("linux/amd64")
				add("linux/arm64")
			default:
				if !platformRe.MatchString(v) {
					return nil, locale.Errorf(
						"invalid image platform %q (use e.g. linux/amd64, linux/arm64, amd64, arm64, or all)",
						"无效的镜像架构 %q（示例：linux/amd64、linux/arm64、amd64、arm64 或 all）",
						tok,
					)
				}
				add(v)
			}
		}
	}
	return out, nil
}

// ValidateImageFormat validates placeholder syntax in image.format / --format.
func ValidateImageFormat(format string) error {
	f := strings.TrimSpace(format)
	if f == "" {
		return nil
	}
	if strings.ContainsAny(f, " \t\r\n") {
		return locale.Errorf("image format %q must not contain whitespace", "镜像格式 %q 不能包含空白字符", f)
	}
	if strings.Count(f, "{") != strings.Count(f, "}") {
		return locale.Errorf("image format %q has unbalanced braces", "镜像格式 %q 花括号不匹配", f)
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(f, -1) {
		switch m[1] {
		case "registry", "workspace", "service", "app", "tag":
		default:
			return locale.Errorf(
				"unknown placeholder {%s} in image format %q (supported: {registry}, {workspace}, {service}, {app}, {tag})",
				"镜像格式 %q 包含未知占位符 {%s}（支持：{registry}、{workspace}、{service}、{app}、{tag}）",
				m[1], f,
			)
		}
	}
	return nil
}

func validateWorkspaceImageConfig(cfg *ImageConfig) error {
	if cfg == nil {
		return nil
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.Registry), " \t\r\n") {
		return locale.Errorf("image.registry %q must not contain whitespace", "image.registry %q 不能包含空白字符", cfg.Registry)
	}
	if err := ValidateImageFormat(cfg.Format); err != nil {
		return err
	}
	if err := ValidateImageTagRule(cfg.Tag); err != nil {
		return locale.Errorf("image.tag: %w", "image.tag：%w", err)
	}
	if _, err := NormalizeImagePlatforms(cfg.Platforms); err != nil {
		return err
	}
	if err := validateDockerfileRelPath("image.dockerfile", cfg.Dockerfile); err != nil {
		return err
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.BuilderImage), " \t\r\n") {
		return locale.Errorf("image.builderImage %q must not contain whitespace", "image.builderImage %q 不能包含空白字符", cfg.BuilderImage)
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.RuntimeImage), " \t\r\n") {
		return locale.Errorf("image.runtimeImage %q must not contain whitespace", "image.runtimeImage %q 不能包含空白字符", cfg.RuntimeImage)
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.AlpineMirror), " \t\r\n") {
		return locale.Errorf("image.alpineMirror %q must not contain whitespace", "image.alpineMirror %q 不能包含空白字符", cfg.AlpineMirror)
	}
	for _, s := range cfg.Secrets {
		if _, _, err := normalizeBuildSecretSpec(s, ""); err != nil {
			return locale.Errorf("image.secrets: %w", "image.secrets：%w", err)
		}
	}
	for _, s := range cfg.SSH {
		if _, _, err := normalizeBuildSSHSpec(s, ""); err != nil {
			return locale.Errorf("image.ssh: %w", "image.ssh：%w", err)
		}
	}
	return nil
}

func validateServiceImageOverride(field string, cfg *ServiceImageOverride) error {
	if cfg == nil {
		return nil
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.Name), " \t\r\n") {
		return locale.Errorf("%s.name %q must not contain whitespace", "%s.name %q 不能包含空白字符", field, cfg.Name)
	}
	if err := ValidateImageTagRule(cfg.Tag); err != nil {
		return locale.Errorf("%s.tag: %w", "%s.tag：%w", field, err)
	}
	if _, err := NormalizeImagePlatforms(cfg.Platforms); err != nil {
		return err
	}
	if err := validateDockerfileRelPath(field+".dockerfile", cfg.Dockerfile); err != nil {
		return err
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.BuilderImage), " \t\r\n") {
		return locale.Errorf("%s.builderImage %q must not contain whitespace", "%s.builderImage %q 不能包含空白字符", field, cfg.BuilderImage)
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.RuntimeImage), " \t\r\n") {
		return locale.Errorf("%s.runtimeImage %q must not contain whitespace", "%s.runtimeImage %q 不能包含空白字符", field, cfg.RuntimeImage)
	}
	if strings.ContainsAny(strings.TrimSpace(cfg.AlpineMirror), " \t\r\n") {
		return locale.Errorf("%s.alpineMirror %q must not contain whitespace", "%s.alpineMirror %q 不能包含空白字符", field, cfg.AlpineMirror)
	}
	for _, s := range cfg.Secrets {
		if _, _, err := normalizeBuildSecretSpec(s, ""); err != nil {
			return locale.Errorf("%s.secrets: %w", "%s.secrets：%w", field, err)
		}
	}
	for _, s := range cfg.SSH {
		if _, _, err := normalizeBuildSSHSpec(s, ""); err != nil {
			return locale.Errorf("%s.ssh: %w", "%s.ssh：%w", field, err)
		}
	}
	return nil
}

func validateDockerfileRelPath(field, raw string) error {
	p := strings.TrimSpace(raw)
	if p == "" {
		return nil
	}
	if strings.ContainsAny(p, "\r\n") {
		return locale.Errorf("%s %q is invalid", "%s %q 无效", field, p)
	}
	if !filepath.IsLocal(p) {
		return locale.Errorf("%s %q must be a relative path inside the service directory", "%s %q 必须是服务目录内的相对路径", field, p)
	}
	return nil
}

// ResolveImageReference formats the final container image reference (<repo>:<tag>).
func ResolveImageReference(registry, format, explicitName, workspace, service, appName, tag string) string {
	reg := strings.Trim(strings.TrimSpace(registry), "/")
	tag = strings.TrimSpace(tag)
	if tag == "" {
		tag = "latest"
	}
	if appName == "" {
		appName = service
	}

	if explicit := strings.TrimSpace(explicitName); explicit != "" {
		if hasExplicitTag(explicit) {
			return normalizeImageRepoCase(explicit)
		}
		return normalizeImageRepoCase(explicit) + ":" + tag
	}

	var ref string
	if f := strings.TrimSpace(format); f != "" {
		replacer := strings.NewReplacer(
			"{registry}", reg,
			"{workspace}", workspace,
			"{service}", service,
			"{app}", appName,
			"{tag}", tag,
		)
		ref = replacer.Replace(f)
		// Collapse accidental leading or duplicate slashes when {registry} is empty.
		for strings.Contains(ref, "//") {
			ref = strings.ReplaceAll(ref, "//", "/")
		}
		ref = strings.TrimPrefix(ref, "/")
		if !hasExplicitTag(ref) {
			ref = ref + ":" + tag
		}
	} else {
		switch {
		case reg != "":
			ref = reg + "/" + service + ":" + tag
		case workspace != "":
			ref = workspace + "-" + service + ":" + tag
		default:
			ref = service + ":" + tag
		}
	}
	return normalizeImageRepoCase(ref)
}

func hasExplicitTag(ref string) bool {
	lastSlash := strings.LastIndex(ref, "/")
	lastColon := strings.LastIndex(ref, ":")
	return lastColon > lastSlash
}

func normalizeImageRepoCase(ref string) string {
	if hasExplicitTag(ref) {
		idx := strings.LastIndex(ref, ":")
		return strings.ToLower(ref[:idx]) + ref[idx:]
	}
	return strings.ToLower(ref)
}

type imageTagContext struct {
	now       time.Time
	workspace string
	service   string
}

func isPresetImageTagRule(lower string) bool {
	switch lower {
	case "latest", "datetime", "datetime-sha", "timestamp", "date", "unix", "git-sha", "git-tag", "git-branch", "branch-sha", "timestamp-sha":
		return true
	default:
		return false
	}
}

func parseEnvTagPlaceholder(token string) (name, fallback string, hasFallback, ok bool) {
	if !strings.HasPrefix(token, "env:") {
		return "", "", false, false
	}
	rest := strings.TrimPrefix(token, "env:")
	if idx := strings.Index(rest, ":-"); idx >= 0 {
		name = rest[:idx]
		fallback = rest[idx+2:]
		hasFallback = true
	} else {
		name = rest
	}
	if !envVarNameRe.MatchString(name) {
		return "", "", false, false
	}
	return name, fallback, hasFallback, true
}

// ValidateImageTagRule checks that an image tag rule (literal, preset, or {placeholder} template) is well-formed.
func ValidateImageTagRule(raw string) error {
	t := strings.TrimSpace(raw)
	if t == "" {
		return nil
	}
	if strings.ContainsAny(t, " \t\r\n") {
		return locale.Errorf("image tag %q must not contain whitespace", "镜像标签 %q 不能包含空白字符", t)
	}
	if strings.Count(t, "{") != strings.Count(t, "}") {
		return locale.Errorf("image tag rule %q has unbalanced braces", "镜像标签规则 %q 包含不匹配的花括号", t)
	}
	if !strings.Contains(t, "{") {
		if isPresetImageTagRule(strings.ToLower(t)) {
			return nil
		}
		return validateResolvedImageTag(t)
	}
	for _, m := range placeholderRe.FindAllStringSubmatch(t, -1) {
		tok := m[1]
		if strings.Contains(tok, "{") || tok == "" {
			return locale.Errorf("image tag rule %q has an invalid placeholder {%s}", "镜像标签规则 %q 包含无效占位符 {%s}", t, tok)
		}
		switch strings.ToLower(tok) {
		case "datetime", "timestamp", "date", "time", "unix", "git-sha", "sha", "git-tag", "git-branch", "branch", "git-dirty", "service", "workspace":
			continue
		}
		if _, _, _, ok := parseEnvTagPlaceholder(tok); ok {
			continue
		}
		return locale.Errorf(
			"unknown placeholder {%s} in image tag rule %q (supported: {datetime}, {timestamp}, {date}, {time}, {unix}, {git-sha}, {sha}, {git-tag}, {git-branch}, {branch}, {git-dirty}, {service}, {workspace}, {env:VAR})",
			"镜像标签规则 %q 包含未知占位符 {%s}（支持：{datetime}、{timestamp}、{date}、{time}、{unix}、{git-sha}、{sha}、{git-tag}、{git-branch}、{branch}、{git-dirty}、{service}、{workspace}、{env:VAR}）",
			tok, t,
		)
	}
	return nil
}

func validateResolvedImageTag(tag string) error {
	if !imageTagRe.MatchString(tag) {
		return locale.Errorf(
			"resolved image tag %q is not a valid OCI tag (must match [A-Za-z0-9_][A-Za-z0-9_.-]{0,127})",
			"生成的镜像标签 %q 不符合 OCI 标签规范（须匹配 [A-Za-z0-9_][A-Za-z0-9_.-]{0,127}）",
			tag,
		)
	}
	return nil
}

func sanitizeTagSegment(raw string) string {
	var b strings.Builder
	b.Grow(len(raw))
	lastDash := false
	for _, r := range raw {
		valid := (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '_' || r == '.' || r == '-'
		if valid {
			if r == '-' {
				if lastDash {
					continue
				}
				lastDash = true
			} else {
				lastDash = false
			}
			b.WriteRune(r)
			continue
		}
		if !lastDash {
			b.WriteByte('-')
			lastDash = true
		}
	}
	return strings.Trim(b.String(), "-.")
}

func resolveImageTagWithContext(ctx context.Context, dir, raw string, tc imageTagContext) (string, error) {
	t := strings.TrimSpace(raw)
	if t == "" {
		return "latest", nil
	}
	if err := ValidateImageTagRule(t); err != nil {
		return "", err
	}
	now := tc.now
	if now.IsZero() {
		now = imageBuildNow()
	}

	var (
		shaLoaded, tagLoaded, branchLoaded, dirtyLoaded bool
		cachedSHA, cachedTag, cachedBranch              string
		cachedDirty                                     bool
	)
	getSHA := func() string {
		if !shaLoaded {
			cachedSHA = gitShortSHA(ctx, dir)
			shaLoaded = true
		}
		if cachedSHA == "" {
			return "dev"
		}
		return cachedSHA
	}
	getTag := func() string {
		if !tagLoaded {
			cachedTag = gitNearestTag(ctx, dir)
			tagLoaded = true
		}
		if cachedTag != "" {
			if s := sanitizeTagSegment(cachedTag); s != "" {
				return s
			}
		}
		return getSHA()
	}
	getBranch := func() string {
		if !branchLoaded {
			cachedBranch = gitCurrentBranch(ctx, dir)
			branchLoaded = true
		}
		if s := sanitizeTagSegment(cachedBranch); s != "" {
			return s
		}
		return "dev"
	}
	getDirty := func() string {
		if !dirtyLoaded {
			cachedDirty = gitIsDirty(ctx, dir)
			dirtyLoaded = true
		}
		if cachedDirty {
			return "-dirty"
		}
		return ""
	}

	if !strings.Contains(t, "{") {
		var resolved string
		switch strings.ToLower(t) {
		case "latest":
			resolved = "latest"
		case "datetime", "timestamp":
			resolved = now.Format("20060102150405")
		case "date":
			resolved = now.Format("20060102")
		case "unix":
			resolved = fmt.Sprintf("%d", now.Unix())
		case "git-sha":
			resolved = getSHA()
		case "git-tag":
			resolved = getTag()
		case "git-branch":
			resolved = getBranch()
		case "branch-sha":
			b := getBranch()
			s := getSHA()
			if b == "dev" && s == "dev" {
				resolved = "dev"
			} else {
				resolved = b + "-" + s
			}
		case "datetime-sha", "timestamp-sha":
			resolved = now.Format("20060102150405") + "-" + getSHA()
		default:
			resolved = t
		}
		if err := validateResolvedImageTag(resolved); err != nil {
			return "", err
		}
		return resolved, nil
	}

	var resolveErr error
	resolved := placeholderRe.ReplaceAllStringFunc(t, func(match string) string {
		if resolveErr != nil {
			return ""
		}
		tok := match[1 : len(match)-1]
		switch strings.ToLower(tok) {
		case "datetime", "timestamp":
			return now.Format("20060102150405")
		case "date":
			return now.Format("20060102")
		case "time":
			return now.Format("150405")
		case "unix":
			return fmt.Sprintf("%d", now.Unix())
		case "git-sha", "sha":
			return getSHA()
		case "git-tag":
			return getTag()
		case "git-branch", "branch":
			return getBranch()
		case "git-dirty":
			return getDirty()
		case "service":
			return sanitizeTagSegment(tc.service)
		case "workspace":
			return sanitizeTagSegment(tc.workspace)
		}
		if name, fallback, hasFallback, ok := parseEnvTagPlaceholder(tok); ok {
			val := strings.TrimSpace(os.Getenv(name))
			if val == "" {
				if !hasFallback {
					resolveErr = locale.Errorf(
						"image tag rule %q requires environment variable %s to be set",
						"镜像标签规则 %q 需要设置环境变量 %s",
						t, name,
					)
					return ""
				}
				val = fallback
			}
			return sanitizeTagSegment(val)
		}
		return match
	})
	if resolveErr != nil {
		return "", resolveErr
	}
	resolved = strings.Trim(resolved, "-.")
	if err := validateResolvedImageTag(resolved); err != nil {
		return "", err
	}
	return resolved, nil
}

func gitShortSHA(ctx context.Context, dir string) string {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "git", "--no-optional-locks", "-C", dir, "rev-parse", "--short=7", "HEAD").Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}

func gitNearestTag(ctx context.Context, dir string) string {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	// Prefer service release tags over sub-module api/v* contract tags when both exist.
	for _, args := range [][]string{
		{"--no-optional-locks", "-C", dir, "describe", "--tags", "--exact-match", "--exclude", "api/*"},
		{"--no-optional-locks", "-C", dir, "describe", "--tags", "--abbrev=0", "--exclude", "api/*"},
		{"--no-optional-locks", "-C", dir, "describe", "--tags", "--exact-match"},
		{"--no-optional-locks", "-C", dir, "describe", "--tags", "--abbrev=0"},
	} {
		if out, err := exec.CommandContext(c, "git", args...).Output(); err == nil {
			if s := strings.TrimSpace(string(out)); s != "" {
				return s
			}
		}
	}
	return ""
}

func gitCurrentBranch(ctx context.Context, dir string) string {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "git", "--no-optional-locks", "-C", dir, "rev-parse", "--abbrev-ref", "HEAD").Output()
	if err != nil {
		return ""
	}
	branch := strings.TrimSpace(string(out))
	if branch == "" || branch == "HEAD" {
		return ""
	}
	return branch
}

func gitIsDirty(ctx context.Context, dir string) bool {
	c, cancel := context.WithTimeout(ctx, 2*time.Second)
	defer cancel()
	out, err := exec.CommandContext(c, "git", "--no-optional-locks", "-C", dir, "status", "--porcelain").Output()
	if err != nil {
		return false
	}
	return strings.TrimSpace(string(out)) != ""
}

func buildDockerCommand(target ImageBuildTarget) ([]string, error) {
	platforms := target.Platforms
	if len(platforms) == 0 {
		platforms = []string{HostLinuxPlatform()}
	}
	multiArch := len(platforms) > 1
	hostPlatform := HostLinuxPlatform()

	var args []string
	switch {
	case multiArch:
		if !target.Push && target.OutputPath == "" {
			return nil, locale.Errorf(
				"multi-platform build (%s) cannot --load directly into classic Docker daemon; pass --push to push to a registry or --output <dir> to export an OCI tar archive",
				"多架构镜像构建（%s）无法直接 --load 到本地 Docker 引擎；请传入 --push 推送到镜像仓库，或传入 --output <目录> 导出本地 OCI tar 包",
				strings.Join(platforms, ","),
			)
		}
		args = append(args, "buildx", "build", "--platform", strings.Join(platforms, ","))
		if target.Push {
			args = append(args, "--push")
		} else {
			args = append(args, "--output", "type=oci,dest="+filepath.ToSlash(target.OutputPath))
		}
	case target.Push:
		args = append(args, "buildx", "build", "--platform", platforms[0], "--push")
	case target.OutputPath != "":
		args = append(args, "buildx", "build", "--platform", platforms[0], "--output", "type=oci,dest="+filepath.ToSlash(target.OutputPath))
	case platforms[0] != hostPlatform:
		args = append(args, "buildx", "build", "--platform", platforms[0], "--load")
	case len(target.Secrets) > 0 || len(target.SSH) > 0:
		args = append(args, "buildx", "build", "--platform", platforms[0], "--load")
	default:
		args = append(args, "build", "--platform", platforms[0])
	}

	args = append(args, "-f", filepath.ToSlash(target.Dockerfile), "-t", target.Image)
	if target.NoCacheFlag() {
		args = append(args, "--no-cache")
	}
	if len(target.BuildArgs) > 0 {
		argKeys := slices.Sorted(maps.Keys(target.BuildArgs))
		for _, k := range argKeys {
			args = append(args, "--build-arg", k+"="+target.BuildArgs[k])
		}
	}
	for _, sec := range target.Secrets {
		args = append(args, "--secret", sec)
	}
	for _, sshSpec := range target.SSH {
		args = append(args, "--ssh", sshSpec)
	}
	args = append(args, ".")
	return args, nil
}

type buildSpecLayer struct {
	specs   []string
	baseDir string
}

func expandPathWithHome(raw, baseDir string) string {
	p := strings.TrimSpace(raw)
	if p == "" {
		return ""
	}
	if p == "~" || strings.HasPrefix(p, "~/") || strings.HasPrefix(p, "~\\") {
		if home, err := os.UserHomeDir(); err == nil && home != "" {
			if p == "~" {
				p = home
			} else {
				p = filepath.Join(home, p[2:])
			}
		}
	} else if baseDir != "" && !filepath.IsAbs(p) {
		p = filepath.Join(baseDir, p)
	}
	return filepath.Clean(p)
}

func normalizeBuildSecretSpec(raw, baseDir string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, "\r\n") {
		return "", "", locale.Errorf("invalid --secret %q (expected e.g. id=netrc,src=~/.netrc)", "无效的 --secret %q（示例：id=netrc,src=~/.netrc）", raw)
	}
	parts := strings.Split(s, ",")
	var (
		id  string
		out = make([]string, 0, len(parts))
	)
	for _, part := range parts {
		part = strings.TrimSpace(part)
		if part == "" {
			return "", "", locale.Errorf("invalid --secret %q (empty field)", "无效的 --secret %q（存在空字段）", raw)
		}
		k, v, ok := strings.Cut(part, "=")
		k = strings.TrimSpace(k)
		v = strings.TrimSpace(v)
		if !ok || k == "" || v == "" {
			return "", "", locale.Errorf("invalid --secret %q (expected key=value fields, e.g. id=netrc,src=~/.netrc)", "无效的 --secret %q（需要 key=value 字段，示例：id=netrc,src=~/.netrc）", raw)
		}
		switch strings.ToLower(k) {
		case "id":
			id = v
			out = append(out, "id="+v)
		case "src", "source":
			out = append(out, k+"="+expandPathWithHome(v, baseDir))
		default:
			out = append(out, k+"="+v)
		}
	}
	if id == "" {
		return "", "", locale.Errorf("invalid --secret %q: missing id=<name>", "无效的 --secret %q：缺少 id=<名称>", raw)
	}
	return id, strings.Join(out, ","), nil
}

func normalizeBuildSSHSpec(raw, baseDir string) (string, string, error) {
	s := strings.TrimSpace(raw)
	if s == "" || strings.ContainsAny(s, " \t\r\n") {
		return "", "", locale.Errorf("invalid --ssh %q (expected e.g. default or github=~/.ssh/id_ed25519)", "无效的 --ssh %q（示例：default 或 github=~/.ssh/id_ed25519）", raw)
	}
	id, rhs, hasEq := strings.Cut(s, "=")
	id = strings.TrimSpace(id)
	if id == "" {
		return "", "", locale.Errorf("invalid --ssh %q: missing ssh id", "无效的 --ssh %q：缺少 ssh 标识", raw)
	}
	if !hasEq {
		return id, id, nil
	}
	if rhs == "" {
		return id, id + "=", nil
	}
	items := strings.Split(rhs, ",")
	expanded := make([]string, 0, len(items))
	for _, item := range items {
		item = strings.TrimSpace(item)
		if item == "" {
			return "", "", locale.Errorf("invalid --ssh %q: empty key/socket path", "无效的 --ssh %q：密钥或 socket 路径为空", raw)
		}
		expanded = append(expanded, expandPathWithHome(item, baseDir))
	}
	return id, id + "=" + strings.Join(expanded, ","), nil
}

func mergeBuildSecrets(layers ...buildSpecLayer) ([]string, error) {
	var (
		order []string
		byID  = map[string]string{}
	)
	for _, layer := range layers {
		for _, raw := range layer.specs {
			id, norm, err := normalizeBuildSecretSpec(raw, layer.baseDir)
			if err != nil {
				return nil, err
			}
			if _, exists := byID[id]; !exists {
				order = append(order, id)
			}
			byID[id] = norm
		}
	}
	if len(order) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

func mergeBuildSSH(layers ...buildSpecLayer) ([]string, error) {
	var (
		order []string
		byID  = map[string]string{}
	)
	for _, layer := range layers {
		for _, raw := range layer.specs {
			id, norm, err := normalizeBuildSSHSpec(raw, layer.baseDir)
			if err != nil {
				return nil, err
			}
			if _, exists := byID[id]; !exists {
				order = append(order, id)
			}
			byID[id] = norm
		}
	}
	if len(order) == 0 {
		return nil, nil
	}
	out := make([]string, 0, len(order))
	for _, id := range order {
		out = append(out, byID[id])
	}
	return out, nil
}

// noCacheMarker is encoded inside buildDockerCommandWithOptions to keep ImageBuildTarget JSON clean.
func (t ImageBuildTarget) NoCacheFlag() bool { return false }

func buildDockerCommandWithOptions(target ImageBuildTarget, noCache bool) ([]string, error) {
	args, err := buildDockerCommand(target)
	if err != nil {
		return nil, err
	}
	if noCache {
		// Insert --no-cache right before the final build context ".".
		args = append(args[:len(args)-1], "--no-cache", ".")
	}
	return append([]string{"docker"}, args...), nil
}

func resolveDockerfilePath(serviceDir, candidate string) (string, error) {
	df := strings.TrimSpace(candidate)
	if df == "" {
		df = "Dockerfile"
	}
	abs := df
	if !filepath.IsAbs(abs) {
		abs = filepath.Join(serviceDir, df)
	}
	info, err := os.Stat(abs)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return "", locale.Errorf(
				"Dockerfile not found at %s (run `goairix upgrade` / `goairix stack upgrade` to generate one, or specify --file <path>)",
				"未找到 Dockerfile（%s）；可运行 `goairix upgrade` / `goairix stack upgrade` 生成，或通过 --file 指定路径",
				abs,
			)
		}
		return "", err
	}
	if info.IsDir() {
		return "", locale.Errorf("Dockerfile path %s is a directory", "Dockerfile 路径 %s 是一个目录", abs)
	}
	return df, nil
}

func safeArchiveFileName(alias, tag string) string {
	clean := func(s string) string {
		var b strings.Builder
		for _, r := range s {
			if (r >= 'a' && r <= 'z') || (r >= 'A' && r <= 'Z') || (r >= '0' && r <= '9') || r == '-' || r == '_' || r == '.' {
				b.WriteRune(r)
			} else {
				b.WriteByte('_')
			}
		}
		return b.String()
	}
	return clean(alias) + "-" + clean(tag) + ".tar"
}

func mergeBuildArgs(goProxy string, layers ...map[string]string) map[string]string {
	merged := map[string]string{}
	for _, layer := range layers {
		for k, v := range layer {
			k = strings.TrimSpace(k)
			if k == "" {
				continue
			}
			merged[k] = v
		}
	}
	if _, has := merged["GOPROXY"]; !has {
		proxy := strings.TrimSpace(goProxy)
		if proxy == "" {
			proxy = strings.TrimSpace(os.Getenv("GOPROXY"))
		}
		if proxy != "" && proxy != "off" {
			merged["GOPROXY"] = proxy
		}
	}
	if len(merged) == 0 {
		return nil
	}
	return merged
}

func baseImageBuildArgs(builderImg, runtimeImg, alpineMirror, dockerfile string) map[string]string {
	var args map[string]string
	setIfPresent := func(k, v string) {
		v = strings.TrimSpace(v)
		if v == "" {
			return
		}
		if args == nil {
			args = map[string]string{}
		}
		args[k] = v
	}
	setIfPresent("BUILDER_IMAGE", builderImg)
	// Keep compatibility with legacy gateway deploy/docker/gateway.Dockerfile which uses ARG GO_IMAGE.
	if strings.TrimSpace(builderImg) != "" && strings.HasSuffix(filepath.ToSlash(dockerfile), "deploy/docker/gateway.Dockerfile") {
		setIfPresent("GO_IMAGE", builderImg)
	}
	setIfPresent("RUNTIME_IMAGE", runtimeImg)
	setIfPresent("ALPINE_MIRROR", alpineMirror)
	return args
}

func resolveGatewayDockerfileCandidate(gwDir, candidate string) string {
	if strings.TrimSpace(candidate) != "" {
		return candidate
	}
	if _, err := os.Stat(filepath.Join(gwDir, "Dockerfile")); err == nil {
		return "Dockerfile"
	}
	legacy := filepath.Join("deploy", "docker", "gateway.Dockerfile")
	if _, err := os.Stat(filepath.Join(gwDir, legacy)); err == nil {
		return filepath.ToSlash(legacy)
	}
	return "Dockerfile"
}

// BuildServiceImage builds a container image for a standalone Goairix service directory.
func BuildServiceImage(ctx context.Context, serviceDir string, opts ImageBuildOptions, lang locale.Language, out io.Writer) (ImageBuildReport, error) {
	if err := ValidateImageFormat(opts.Format); err != nil {
		return ImageBuildReport{}, err
	}
	if err := ValidateImageTagRule(opts.Tag); err != nil {
		return ImageBuildReport{}, err
	}
	absDir, err := canonicalPath(serviceDir)
	if err != nil {
		return ImageBuildReport{}, err
	}
	rootFS, err := os.OpenRoot(absDir)
	if err != nil {
		return ImageBuildReport{}, err
	}
	proj, projErr := scaffold.ReadProject(rootFS)
	_ = rootFS.Close()

	svcName := filepath.Base(absDir)
	if projErr == nil && proj.Name != "" {
		svcName = proj.Name
	}

	df, err := resolveDockerfilePath(absDir, opts.Dockerfile)
	if err != nil {
		return ImageBuildReport{}, err
	}

	platforms, err := NormalizeImagePlatforms(opts.Platforms)
	if err != nil {
		return ImageBuildReport{}, err
	}
	if len(platforms) == 0 {
		platforms = []string{HostLinuxPlatform()}
	}

	tag, err := resolveImageTagWithContext(ctx, absDir, opts.Tag, imageTagContext{
		now:     imageBuildNow(),
		service: svcName,
	})
	if err != nil {
		return ImageBuildReport{}, err
	}
	imageRef := ResolveImageReference(opts.Registry, opts.Format, opts.Image, "", svcName, svcName, tag)

	var outPath string
	if strings.TrimSpace(opts.OutputDir) != "" {
		absOut, err := filepath.Abs(opts.OutputDir)
		if err != nil {
			return ImageBuildReport{}, err
		}
		outPath = filepath.Join(absOut, safeArchiveFileName(svcName, tag))
	}

	buildArgs := mergeBuildArgs(
		"",
		baseImageBuildArgs(opts.BuilderImage, opts.RuntimeImage, opts.AlpineMirror, df),
		opts.BuildArgs,
	)
	secrets, err := mergeBuildSecrets(buildSpecLayer{specs: opts.Secrets, baseDir: absDir})
	if err != nil {
		return ImageBuildReport{}, err
	}
	sshSpecs, err := mergeBuildSSH(buildSpecLayer{specs: opts.SSH, baseDir: absDir})
	if err != nil {
		return ImageBuildReport{}, err
	}

	target := ImageBuildTarget{
		Alias:      svcName,
		AppName:    svcName,
		Dir:        absDir,
		Dockerfile: df,
		Image:      imageRef,
		Tag:        tag,
		Platforms:  platforms,
		Push:       opts.Push,
		OutputPath: outPath,
		BuildArgs:  buildArgs,
		Secrets:    secrets,
		SSH:        sshSpecs,
	}
	cmdArgs, err := buildDockerCommandWithOptions(target, opts.NoCache)
	if err != nil {
		return ImageBuildReport{}, err
	}
	target.Command = cmdArgs

	report := ImageBuildReport{
		Mode:    "service",
		DryRun:  opts.DryRun,
		Targets: []ImageBuildTarget{target},
	}
	if opts.DryRun {
		return report, WriteImageBuildReport(report, opts.JSON, lang, out)
	}
	if err := executeImageBuildTargets(ctx, &report, lang, out, opts.JSON); err != nil {
		return report, err
	}
	return report, WriteImageBuildReport(report, opts.JSON, lang, out)
}

// BuildWorkspaceImages builds container images for all or selected services (and optionally gateway) in a stack workspace.
func BuildWorkspaceImages(ctx context.Context, root string, opts ImageBuildOptions, lang locale.Language, out io.Writer) (ImageBuildReport, error) {
	if err := ValidateImageFormat(opts.Format); err != nil {
		return ImageBuildReport{}, err
	}
	if err := ValidateImageTagRule(opts.Tag); err != nil {
		return ImageBuildReport{}, err
	}
	root, err := checkStackDirectory(root)
	if err != nil {
		return ImageBuildReport{}, err
	}
	m, err := Load(root)
	if err != nil {
		return ImageBuildReport{}, err
	}
	plan, err := PreviewPlan(root, m)
	if err != nil {
		return ImageBuildReport{}, err
	}

	if opts.Image != "" && len(opts.Targets) != 1 {
		return ImageBuildReport{}, locale.Errorf(
			"--image can only be used when building a single service target",
			"--image 仅可在指定单个服务目标时使用",
		)
	}

	cliPlatforms, err := NormalizeImagePlatforms(opts.Platforms)
	if err != nil {
		return ImageBuildReport{}, err
	}

	var wsCfg ImageConfig
	if m.Image != nil {
		wsCfg = *m.Image
	}
	wsPlatforms, err := NormalizeImagePlatforms(wsCfg.Platforms)
	if err != nil {
		return ImageBuildReport{}, err
	}

	svcByAlias := map[string]ServicePlan{}
	for _, s := range plan.Services {
		svcByAlias[s.Alias] = s
	}

	// Determine target aliases to build.
	var selectedAliases []string
	if len(opts.Targets) > 0 {
		seen := map[string]bool{}
		for _, a := range opts.Targets {
			if seen[a] {
				continue
			}
			seen[a] = true
			if a == "gateway" {
				if !m.GatewayEnabled() || plan.Gateway == nil {
					return ImageBuildReport{}, locale.Errorf("managed gateway is not enabled in %s", "%s 中未启用托管网关", ManifestFile)
				}
				selectedAliases = append(selectedAliases, a)
				continue
			}
			if _, ok := svcByAlias[a]; !ok {
				return ImageBuildReport{}, locale.Errorf("unknown stack service %q", "stack 中没有服务 %q", a)
			}
			selectedAliases = append(selectedAliases, a)
		}
	} else {
		for _, s := range plan.Services {
			selectedAliases = append(selectedAliases, s.Alias)
		}
		// Include gateway automatically in full workspace build only if it is checked out and has a Dockerfile.
		if m.GatewayEnabled() && plan.Gateway != nil && !plan.Gateway.PendingClone {
			gwDF := ""
			if m.Gateway.Image != nil && m.Gateway.Image.Dockerfile != "" {
				gwDF = m.Gateway.Image.Dockerfile
			} else if wsCfg.Dockerfile != "" {
				gwDF = wsCfg.Dockerfile
			}
			gwDF = resolveGatewayDockerfileCandidate(plan.Gateway.Path, gwDF)
			if _, serr := os.Stat(filepath.Join(plan.Gateway.Path, gwDF)); serr == nil {
				selectedAliases = append(selectedAliases, "gateway")
			}
		}
	}

	if len(selectedAliases) == 0 {
		return ImageBuildReport{}, locale.Errorf("no services configured in %s", "%s 中尚未配置任何服务", ManifestFile)
	}

	var absOutDir string
	if strings.TrimSpace(opts.OutputDir) != "" {
		absOutDir, err = filepath.Abs(opts.OutputDir)
		if err != nil {
			return ImageBuildReport{}, err
		}
	}

	buildTime := imageBuildNow()
	targets := make([]ImageBuildTarget, 0, len(selectedAliases))
	for _, alias := range selectedAliases {
		var (
			dir      string
			appName  string
			pending  bool
			override *ServiceImageOverride
		)
		if alias == "gateway" {
			dir = plan.Gateway.Path
			appName = "gateway"
			pending = plan.Gateway.PendingClone
			override = m.Gateway.Image
		} else {
			sp := svcByAlias[alias]
			dir = sp.Path
			appName = sp.Name
			pending = sp.PendingClone
			override = sp.Binding.Image
		}
		if pending {
			return ImageBuildReport{}, locale.Errorf(
				"target %s is not checked out locally yet; run `goairix stack sync` first",
				"目标 %s 尚未检出到本地，请先运行 `goairix stack sync`",
				alias,
			)
		}

		dfCandidate := wsCfg.Dockerfile
		if override != nil && override.Dockerfile != "" {
			dfCandidate = override.Dockerfile
		}
		if opts.Dockerfile != "" {
			dfCandidate = opts.Dockerfile
		}
		if alias == "gateway" {
			dfCandidate = resolveGatewayDockerfileCandidate(dir, dfCandidate)
		}
		df, err := resolveDockerfilePath(dir, dfCandidate)
		if err != nil {
			return ImageBuildReport{}, locale.Errorf("%s: %w", "%s：%w", alias, err)
		}

		// Platform priority: CLI --platform > service image.platforms > workspace image.platforms > host arch.
		var platforms []string
		switch {
		case len(cliPlatforms) > 0:
			platforms = cliPlatforms
		case override != nil && len(override.Platforms) > 0:
			platforms, err = NormalizeImagePlatforms(override.Platforms)
			if err != nil {
				return ImageBuildReport{}, err
			}
		case len(wsPlatforms) > 0:
			platforms = wsPlatforms
		default:
			platforms = []string{HostLinuxPlatform()}
		}

		// Tag priority: CLI --tag > service image.tag > workspace image.tag > latest.
		rawTag := wsCfg.Tag
		if override != nil && override.Tag != "" {
			rawTag = override.Tag
		}
		if opts.Tag != "" {
			rawTag = opts.Tag
		}
		tag, err := resolveImageTagWithContext(ctx, dir, rawTag, imageTagContext{
			now:       buildTime,
			workspace: m.Name,
			service:   alias,
		})
		if err != nil {
			return ImageBuildReport{}, err
		}

		registry := wsCfg.Registry
		if opts.Registry != "" {
			registry = opts.Registry
		}
		format := wsCfg.Format
		if opts.Format != "" {
			format = opts.Format
		}
		explicitName := ""
		if override != nil && override.Name != "" {
			explicitName = override.Name
		}
		if opts.Image != "" {
			explicitName = opts.Image
		}
		imageRef := ResolveImageReference(registry, format, explicitName, m.Name, alias, appName, tag)

		push := wsCfg.Push
		if opts.PushExplicit {
			push = opts.Push
		}

		var outPath string
		if absOutDir != "" {
			outPath = filepath.Join(absOutDir, safeArchiveFileName(alias, tag))
		}

		var (
			svcBuildArgs   map[string]string
			svcBaseImgArgs map[string]string
			svcSecrets     []string
			svcSSH         []string
		)
		if override != nil {
			svcBuildArgs = override.BuildArgs
			svcBaseImgArgs = baseImageBuildArgs(override.BuilderImage, override.RuntimeImage, override.AlpineMirror, df)
			svcSecrets = override.Secrets
			svcSSH = override.SSH
		}
		mergedArgs := mergeBuildArgs(
			m.GoProxy,
			baseImageBuildArgs(wsCfg.BuilderImage, wsCfg.RuntimeImage, wsCfg.AlpineMirror, df),
			wsCfg.BuildArgs,
			svcBaseImgArgs,
			svcBuildArgs,
			baseImageBuildArgs(opts.BuilderImage, opts.RuntimeImage, opts.AlpineMirror, df),
			opts.BuildArgs,
		)
		mergedSecrets, err := mergeBuildSecrets(
			buildSpecLayer{specs: wsCfg.Secrets, baseDir: root},
			buildSpecLayer{specs: svcSecrets, baseDir: root},
			buildSpecLayer{specs: opts.Secrets, baseDir: root},
		)
		if err != nil {
			return ImageBuildReport{}, locale.Errorf("%s: %w", "%s：%w", alias, err)
		}
		mergedSSH, err := mergeBuildSSH(
			buildSpecLayer{specs: wsCfg.SSH, baseDir: root},
			buildSpecLayer{specs: svcSSH, baseDir: root},
			buildSpecLayer{specs: opts.SSH, baseDir: root},
		)
		if err != nil {
			return ImageBuildReport{}, locale.Errorf("%s: %w", "%s：%w", alias, err)
		}

		t := ImageBuildTarget{
			Alias:      alias,
			AppName:    appName,
			Dir:        dir,
			Dockerfile: df,
			Image:      imageRef,
			Tag:        tag,
			Platforms:  platforms,
			Push:       push,
			OutputPath: outPath,
			BuildArgs:  mergedArgs,
			Secrets:    mergedSecrets,
			SSH:        mergedSSH,
		}
		cmdArgs, err := buildDockerCommandWithOptions(t, opts.NoCache)
		if err != nil {
			return ImageBuildReport{}, locale.Errorf("%s: %w", "%s：%w", alias, err)
		}
		t.Command = cmdArgs
		targets = append(targets, t)
	}

	report := ImageBuildReport{
		Mode:      "workspace",
		Workspace: m.Name,
		DryRun:    opts.DryRun,
		Targets:   targets,
	}
	if opts.DryRun {
		return report, WriteImageBuildReport(report, opts.JSON, lang, out)
	}
	if err := executeImageBuildTargets(ctx, &report, lang, out, opts.JSON); err != nil {
		return report, err
	}
	return report, WriteImageBuildReport(report, opts.JSON, lang, out)
}

func executeImageBuildTargets(ctx context.Context, report *ImageBuildReport, lang locale.Language, out io.Writer, quietJSON bool) error {
	if _, err := exec.LookPath("docker"); err != nil {
		return locale.Errorf("docker command not found in PATH; install Docker Desktop / Docker Engine first", "PATH 中未找到 docker 命令，请先安装 Docker Desktop / Docker Engine")
	}
	streamOut := out
	if quietJSON {
		streamOut = os.Stderr
	}
	for i := range report.Targets {
		t := &report.Targets[i]
		if t.OutputPath != "" {
			if err := os.MkdirAll(filepath.Dir(t.OutputPath), 0o755); err != nil {
				return err
			}
		}
		writeProgress(
			streamOut, lang,
			"[build] (%d/%d) Building %s → %s (%s)…\n",
			"[build] (%d/%d) 正在构建 %s → %s（%s）…\n",
			i+1, len(report.Targets), t.Alias, t.Image, strings.Join(t.Platforms, ","),
		)
		start := time.Now()
		cmd := exec.CommandContext(ctx, t.Command[0], t.Command[1:]...)
		cmd.Dir = t.Dir
		if (len(t.Secrets) > 0 || len(t.SSH) > 0) && os.Getenv("DOCKER_BUILDKIT") == "" {
			cmd.Env = append(os.Environ(), "DOCKER_BUILDKIT=1")
		}
		cmd.Stdout = streamOut
		cmd.Stderr = streamOut
		if err := cmd.Run(); err != nil {
			return locale.Errorf("docker build failed for %s (%s): %w", "构建 %s（%s）失败：%w", t.Alias, t.Image, err)
		}
		t.Built = true
		t.DurationMS = time.Since(start).Milliseconds()
	}
	return nil
}

// WriteImageBuildReport writes the build plan/summary in human-readable or JSON format.
func WriteImageBuildReport(rep ImageBuildReport, asJSON bool, lang locale.Language, out io.Writer) error {
	if asJSON {
		enc := json.NewEncoder(out)
		enc.SetIndent("", "  ")
		return enc.Encode(rep)
	}
	if rep.DryRun {
		if _, err := fmt.Fprintln(out, lang.Text("Planned container image builds (dry-run):", "待构建容器镜像预览（dry-run）：")); err != nil {
			return err
		}
	} else {
		if _, err := fmt.Fprintln(out, lang.Text("Built container images:", "容器镜像构建完成：")); err != nil {
			return err
		}
	}
	for _, t := range rep.Targets {
		dest := lang.Text("local docker", "本地 Docker")
		if t.Push {
			dest = lang.Text("push to registry", "推送到镜像仓库")
		} else if t.OutputPath != "" {
			dest = "OCI tar: " + t.OutputPath
		}
		if _, err := fmt.Fprintf(out, "  - %-14s %s  [%s] (%s)\n", t.Alias, t.Image, strings.Join(t.Platforms, ","), dest); err != nil {
			return err
		}
		if rep.DryRun {
			if _, err := fmt.Fprintf(out, "    cmd: %s\n", strings.Join(t.Command, " ")); err != nil {
				return err
			}
		}
	}
	return nil
}
