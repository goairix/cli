package stack

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"gopkg.in/yaml.v3"

	"github.com/goairix/cli/internal/locale"
	"github.com/goairix/cli/internal/scaffold"
)

func TestNormalizeImagePlatforms(t *testing.T) {
	got, err := NormalizeImagePlatforms([]string{"amd64,arm64", "linux/amd64"})
	if err != nil {
		t.Fatal(err)
	}
	want := []string{"linux/amd64", "linux/arm64"}
	if !slices.Equal(got, want) {
		t.Fatalf("got %v, want %v", got, want)
	}

	all, err := NormalizeImagePlatforms([]string{"all"})
	if err != nil || !slices.Equal(all, want) {
		t.Fatalf("all = %v %v, want %v", all, err, want)
	}

	host, err := NormalizeImagePlatforms([]string{"host"})
	if err != nil || !slices.Equal(host, []string{HostLinuxPlatform()}) {
		t.Fatalf("host = %v %v, want [%s]", host, err, HostLinuxPlatform())
	}

	if _, err := NormalizeImagePlatforms([]string{"invalid_platform!"}); err == nil {
		t.Fatal("expected invalid platform error")
	}
}

func TestResolveImageReferenceAndValidation(t *testing.T) {
	cases := []struct {
		name     string
		registry string
		format   string
		explicit string
		ws       string
		svc      string
		app      string
		tag      string
		want     string
	}{
		{
			name: "default-standalone",
			svc:  "passport", tag: "v1.0.0",
			want: "passport:v1.0.0",
		},
		{
			name: "default-workspace",
			ws:   "shop", svc: "passport", tag: "latest",
			want: "shop-passport:latest",
		},
		{
			name:     "default-with-registry",
			registry: "registry.example.com/team/", ws: "shop", svc: "passport", tag: "v1.2.0",
			want: "registry.example.com/team/passport:v1.2.0",
		},
		{
			name:     "custom-format-with-registry",
			registry: "ghcr.io/goairix", format: "{registry}/{workspace}-{service}:{tag}", ws: "Shop", svc: "Order", tag: "abc1234",
			want: "ghcr.io/goairix/shop-order:abc1234",
		},
		{
			name:   "custom-format-empty-registry-strips-leading-slash",
			format: "{registry}/{workspace}/{service}:{tag}", ws: "shop", svc: "order", tag: "dev",
			want: "shop/order:dev",
		},
		{
			name:     "explicit-name-without-tag",
			explicit: "myreg.io/custom/svc", tag: "v2",
			want: "myreg.io/custom/svc:v2",
		},
		{
			name:     "explicit-name-with-tag",
			explicit: "myreg.io/custom/svc:pinned", tag: "v2",
			want: "myreg.io/custom/svc:pinned",
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got := ResolveImageReference(tc.registry, tc.format, tc.explicit, tc.ws, tc.svc, tc.app, tc.tag)
			if got != tc.want {
				t.Fatalf("got %q, want %q", got, tc.want)
			}
		})
	}

	if err := ValidateImageFormat("{registry}/{unknown}:{tag}"); err == nil {
		t.Fatal("expected unknown placeholder error")
	}
	if err := ValidateImageFormat("{registry}/{service"); err == nil {
		t.Fatal("expected unbalanced braces error")
	}
}

func TestBuildServiceImageDryRunAndMultiArchGuard(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Build Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "build@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Build Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "build@example.org")

	parent := t.TempDir()
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	p, err := scaffold.NewProject(pack, "billing", "example.com/shop/billing", []string{"http", "health"})
	if err != nil {
		t.Fatal(err)
	}
	if err := scaffold.Create(t.Context(), parent, p); err != nil {
		t.Fatal(err)
	}
	svcDir := filepath.Join(parent, "billing")

	// Scaffolded service must include a tailored Dockerfile by default.
	dfBytes, err := os.ReadFile(filepath.Join(svcDir, "Dockerfile"))
	if err != nil {
		t.Fatalf("expected generated Dockerfile: %v", err)
	}
	if !strings.Contains(string(dfBytes), "EXPOSE 8080 5000") || !strings.Contains(string(dfBytes), `ENTRYPOINT ["/app/billing"]`) {
		t.Fatalf("unexpected generated Dockerfile:\n%s", string(dfBytes))
	}

	// Default single-arch (host platform) dry-run JSON.
	var out bytes.Buffer
	rep, err := BuildServiceImage(t.Context(), svcDir, ImageBuildOptions{
		Tag:    "v1.0.0",
		DryRun: true,
		JSON:   true,
	}, locale.English, &out)
	if err != nil {
		t.Fatalf("dry-run build failed: %v", err)
	}
	if rep.Mode != "service" || len(rep.Targets) != 1 {
		t.Fatalf("unexpected report: %+v", rep)
	}
	if rep.Targets[0].Image != "billing:v1.0.0" || !slices.Equal(rep.Targets[0].Platforms, []string{HostLinuxPlatform()}) {
		t.Fatalf("unexpected target: %+v", rep.Targets[0])
	}
	var parsed ImageBuildReport
	if err := json.Unmarshal(out.Bytes(), &parsed); err != nil {
		t.Fatalf("invalid JSON output: %v\n%s", err, out.String())
	}

	// Multi-arch without --push or --output must fail cleanly with localized message.
	_, err = BuildServiceImage(t.Context(), svcDir, ImageBuildOptions{
		Platforms: []string{"linux/amd64,linux/arm64"},
		DryRun:    true,
	}, locale.Chinese, &bytes.Buffer{})
	if err == nil || !strings.Contains(err.Error(), "multi-platform") {
		t.Fatalf("expected multi-platform output error, got %v", err)
	}

	// Multi-arch with --push succeeds in dry-run and uses buildx --push.
	rep, err = BuildServiceImage(t.Context(), svcDir, ImageBuildOptions{
		Registry:  "registry.example.com/team",
		Tag:       "git-sha",
		Platforms: []string{"all"},
		Push:      true,
		NoCache:   true,
		BuildArgs: map[string]string{"APP_ENV": "prod"},
		DryRun:    true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("multi-arch --push dry-run failed: %v", err)
	}
	cmd := strings.Join(rep.Targets[0].Command, " ")
	for _, want := range []string{"docker buildx build", "--platform linux/amd64,linux/arm64", "--push", "--build-arg APP_ENV=prod", "--no-cache"} {
		if !strings.Contains(cmd, want) {
			t.Errorf("command missing %q: %s", want, cmd)
		}
	}

	// Multi-arch with --output exports OCI tar archive.
	outDir := filepath.Join(t.TempDir(), "dist")
	rep, err = BuildServiceImage(t.Context(), svcDir, ImageBuildOptions{
		Platforms: []string{"linux/amd64,linux/arm64"},
		OutputDir: outDir,
		DryRun:    true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("multi-arch --output dry-run failed: %v", err)
	}
	if !strings.HasSuffix(rep.Targets[0].OutputPath, "billing-latest.tar") {
		t.Fatalf("unexpected output path: %q", rep.Targets[0].OutputPath)
	}

	// Missing Dockerfile must error clearly.
	if err := os.Remove(filepath.Join(svcDir, "Dockerfile")); err != nil {
		t.Fatal(err)
	}
	if _, err := BuildServiceImage(t.Context(), svcDir, ImageBuildOptions{DryRun: true}, locale.English, &bytes.Buffer{}); err == nil || !strings.Contains(err.Error(), "Dockerfile not found") {
		t.Fatalf("expected missing Dockerfile error, got %v", err)
	}
}

func TestBuildWorkspaceImagesManifestFormatAndSelection(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Build Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "build@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Build Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "build@example.org")

	parent := t.TempDir()
	m := Manifest{
		SchemaVersion:  CurrentSchemaVersion,
		Name:           "mall",
		GoModulePrefix: "example.com/mall",
		GoProxy:        "https://goproxy.cn,direct",
		Image: &ImageConfig{
			Registry:     "registry.internal/mall",
			Format:       "{registry}/{workspace}-{service}:{tag}",
			Tag:          "v2.0.0",
			Platforms:    []string{"linux/amd64"},
			BuilderImage: "registry.internal/base/golang:1.26.11-alpine",
			RuntimeImage: "registry.internal/base/alpine:3.21",
			AlpineMirror: "mirrors.aliyun.com",
			BuildArgs:    map[string]string{"ENV": "staging"},
		},
	}
	if err := Init(parent, m); err != nil {
		t.Fatal(err)
	}
	ws := filepath.Join(parent, "mall")

	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"order", "user"} {
		p, err := scaffold.NewProject(pack, name, "example.com/mall/"+name, []string{"http", "health"})
		if err != nil {
			t.Fatal(err)
		}
		if err := scaffold.Create(t.Context(), ws, p); err != nil {
			t.Fatal(err)
		}
	}

	loaded, err := Load(ws)
	if err != nil {
		t.Fatal(err)
	}
	loaded.Services = map[string]Service{
		"order": {Path: "./order"},
		"user": {
			Path: "./user",
			Image: &ServiceImageOverride{
				Name:      "registry.internal/custom-user",
				Tag:       "canary",
				BuildArgs: map[string]string{"TIER": "core"},
			},
		},
	}
	raw, err := yaml.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	// Build ALL services in dry-run.
	rep, err := BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{DryRun: true}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("workspace build all failed: %v", err)
	}
	if len(rep.Targets) != 2 {
		t.Fatalf("expected 2 targets, got %d", len(rep.Targets))
	}
	byAlias := map[string]ImageBuildTarget{}
	for _, item := range rep.Targets {
		byAlias[item.Alias] = item
	}
	if byAlias["order"].Image != "registry.internal/mall/mall-order:v2.0.0" {
		t.Errorf("order image = %q", byAlias["order"].Image)
	}
	if byAlias["user"].Image != "registry.internal/custom-user:canary" {
		t.Errorf("user image = %q", byAlias["user"].Image)
	}
	if byAlias["user"].BuildArgs["GOPROXY"] != "https://goproxy.cn,direct" ||
		byAlias["user"].BuildArgs["ENV"] != "staging" ||
		byAlias["user"].BuildArgs["TIER"] != "core" ||
		byAlias["user"].BuildArgs["BUILDER_IMAGE"] != "registry.internal/base/golang:1.26.11-alpine" ||
		byAlias["user"].BuildArgs["RUNTIME_IMAGE"] != "registry.internal/base/alpine:3.21" ||
		byAlias["user"].BuildArgs["ALPINE_MIRROR"] != "mirrors.aliyun.com" {
		t.Errorf("unexpected merged buildArgs: %+v", byAlias["user"].BuildArgs)
	}

	// Build single specified service with CLI tag + platform override.
	rep, err = BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{
		Targets:   []string{"order"},
		Tag:       "v2.1.0",
		Platforms: []string{"arm64"},
		DryRun:    true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("workspace build subset failed: %v", err)
	}
	if len(rep.Targets) != 1 || rep.Targets[0].Alias != "order" || rep.Targets[0].Image != "registry.internal/mall/mall-order:v2.1.0" {
		t.Fatalf("unexpected subset target: %+v", rep.Targets)
	}
	if !slices.Equal(rep.Targets[0].Platforms, []string{"linux/arm64"}) {
		t.Fatalf("unexpected platforms: %v", rep.Targets[0].Platforms)
	}

	// Unknown service alias must fail cleanly.
	if _, err := BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{Targets: []string{"ghost"}, DryRun: true}, locale.English, &bytes.Buffer{}); err == nil {
		t.Fatal("expected unknown service alias error")
	}

	// Gateway legacy deploy/docker/gateway.Dockerfile fallback + GO_IMAGE injection.
	gwDir := filepath.Join(ws, "gateway")
	writeMinimalGateway(t, gwDir)
	writeTestFile(t, filepath.Join(gwDir, "deploy", "docker", "gateway.Dockerfile"), "ARG GO_IMAGE=golang:1.26.11-alpine\nFROM ${GO_IMAGE}\n")
	loaded.Gateway = &Gateway{Enabled: true, Path: "./gateway", Listen: "127.0.0.1:8080"}
	rawGW, err := yaml.Marshal(loaded)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ManifestFile), rawGW, 0o644); err != nil {
		t.Fatal(err)
	}
	gwRep, err := BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{Targets: []string{"gateway"}, DryRun: true}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("gateway legacy Dockerfile fallback failed: %v", err)
	}
	if len(gwRep.Targets) != 1 || gwRep.Targets[0].Dockerfile != "deploy/docker/gateway.Dockerfile" ||
		gwRep.Targets[0].BuildArgs["BUILDER_IMAGE"] != "registry.internal/base/golang:1.26.11-alpine" ||
		gwRep.Targets[0].BuildArgs["GO_IMAGE"] != "registry.internal/base/golang:1.26.11-alpine" {
		t.Fatalf("unexpected gateway build target: %+v", gwRep.Targets)
	}

	// Unified batch timestamp across multiple services in one workspace build.
	origNow := imageBuildNow
	fixedNow := time.Date(2026, 12, 21, 12, 34, 56, 0, time.UTC)
	ticks := 0
	imageBuildNow = func() time.Time {
		ticks++
		return fixedNow.Add(time.Duration(ticks) * time.Second)
	}
	t.Cleanup(func() { imageBuildNow = origNow })
	tsRep, err := BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{
		Targets: []string{"user", "order"},
		Tag:     "dev-{timestamp}",
		DryRun:  true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("workspace build with timestamp rule failed: %v", err)
	}
	if len(tsRep.Targets) != 2 || tsRep.Targets[0].Tag != "dev-20261221123457" || tsRep.Targets[1].Tag != "dev-20261221123457" {
		t.Fatalf("expected identical batch timestamp across services, got %+v", tsRep.Targets)
	}
}

func TestImageTagGenerationRules(t *testing.T) {
	t.Setenv("GIT_CONFIG_GLOBAL", os.DevNull)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "1")
	t.Setenv("GIT_AUTHOR_NAME", "Tag Test")
	t.Setenv("GIT_AUTHOR_EMAIL", "tag@example.org")
	t.Setenv("GIT_COMMITTER_NAME", "Tag Test")
	t.Setenv("GIT_COMMITTER_EMAIL", "tag@example.org")
	t.Setenv("BUILD_NUM", "42")

	repo := t.TempDir()
	runGit := func(args ...string) string {
		t.Helper()
		cmd := exec.CommandContext(t.Context(), "git", args...)
		cmd.Dir = repo
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
		return strings.TrimSpace(string(out))
	}
	runGit("init", "-b", "feat/user-auth")
	writeTestFile(t, filepath.Join(repo, "README.md"), "hello\n")
	runGit("add", "README.md")
	runGit("commit", "-m", "chore: init")
	sha := runGit("rev-parse", "--short=7", "HEAD")
	runGit("tag", "api/v0.1.0")
	runGit("tag", "v1.4.0")

	fixed := time.Date(2026, 12, 21, 9, 8, 7, 0, time.UTC)
	tc := imageTagContext{now: fixed, workspace: "mall", service: "passport"}

	cases := []struct {
		rule string
		want string
	}{
		{"", "latest"},
		{"latest", "latest"},
		{"v2.0.0-rc.1", "v2.0.0-rc.1"},
		{"datetime", "20261221090807"},
		{"datetime-sha", "20261221090807-" + sha},
		{"timestamp", "20261221090807"},
		{"date", "20261221"},
		{"unix", "1797844087"},
		{"git-sha", sha},
		{"git-tag", "v1.4.0"}, // prefers service release tag over api/v0.1.0
		{"git-branch", "feat-user-auth"},
		{"branch-sha", "feat-user-auth-" + sha},
		{"timestamp-sha", "20261221090807-" + sha},
		{"dev-{datetime}", "dev-20261221090807"},
		{"dev-{timestamp}", "dev-20261221090807"},
		{"{branch}-{date}-{sha}{git-dirty}", "feat-user-auth-20261221-" + sha},
		{"{workspace}-{service}-{time}", "mall-passport-090807"},
		{"ci-{env:BUILD_NUM}-{sha}", "ci-42-" + sha},
		{"ci-{env:UNSET_BUILD_VAR:-local}-{date}", "ci-local-20261221"},
	}
	for _, c := range cases {
		t.Run(c.rule, func(t *testing.T) {
			got, err := resolveImageTagWithContext(t.Context(), repo, c.rule, tc)
			if err != nil {
				t.Fatalf("resolve %q failed: %v", c.rule, err)
			}
			if got != c.want {
				t.Fatalf("resolve %q = %q, want %q", c.rule, got, c.want)
			}
		})
	}

	// Dirty tree appends -dirty when {git-dirty} is used.
	writeTestFile(t, filepath.Join(repo, "dirty.txt"), "x\n")
	dirtyTag, err := resolveImageTagWithContext(t.Context(), repo, "dev-{sha}{git-dirty}", tc)
	if err != nil || dirtyTag != "dev-"+sha+"-dirty" {
		t.Fatalf("dirty tag = %q, %v; want dev-%s-dirty", dirtyTag, err, sha)
	}

	// Invalid rules and missing required env vars must fail clearly.
	for _, bad := range []string{
		"bad/tag",
		"-leading-dash",
		"dev-{unknown}",
		"dev-{timestamp",
		"dev-{}",
		"dev-{env:123BAD}",
		"has space",
	} {
		if err := ValidateImageTagRule(bad); err == nil {
			t.Errorf("ValidateImageTagRule(%q) expected error", bad)
		}
	}
	if _, err := resolveImageTagWithContext(t.Context(), repo, "ci-{env:DEFINITELY_MISSING_VAR}", tc); err == nil {
		t.Fatal("expected error for unset required env placeholder")
	}
}

func TestImageBuildSecretsAndSSH(t *testing.T) {
	home, err := os.UserHomeDir()
	if err != nil || home == "" {
		t.Skip("no user home dir available")
	}

	ws := t.TempDir()
	userDir := filepath.Join(ws, "user")
	writeMinimalService(t, userDir, "user", "example.com/mall/user", []string{"http", "health"})
	writeTestFile(t, filepath.Join(userDir, "Dockerfile"), "FROM alpine:3.21\n")

	manifest := Manifest{
		SchemaVersion: CurrentSchemaVersion,
		Name:          "mall",
		Image: &ImageConfig{
			Registry: "registry.internal/mall",
			Secrets:  []string{"id=netrc,src=~/.netrc", "id=local_cred,src=./local/cred.txt"},
			SSH:      []string{"default"},
		},
		Services: map[string]Service{
			"user": {
				Path: "./user",
				Image: &ServiceImageOverride{
					Secrets: []string{"id=netrc,src=~/.custom-netrc", "id=gh_token,env=GITHUB_TOKEN"},
					SSH:     []string{"github=~/.ssh/id_ed25519"},
				},
			},
		},
	}
	raw, err := yaml.Marshal(manifest)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(ws, ManifestFile), raw, 0o644); err != nil {
		t.Fatal(err)
	}

	rep, err := BuildWorkspaceImages(t.Context(), ws, ImageBuildOptions{
		Targets: []string{"user"},
		Secrets: []string{"id=cli_sec,env=CI_JOB_TOKEN"},
		SSH:     []string{"default=~/.ssh/custom_key"},
		DryRun:  true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("workspace build with secrets/ssh failed: %v", err)
	}
	if len(rep.Targets) != 1 {
		t.Fatalf("expected 1 target, got %d", len(rep.Targets))
	}
	tgt := rep.Targets[0]

	// Using --secret or --ssh must switch host-arch local build to buildx build --load.
	cmdStr := strings.Join(tgt.Command, " ")
	if !strings.HasPrefix(cmdStr, "docker buildx build --platform ") || !strings.Contains(cmdStr, " --load ") {
		t.Fatalf("expected buildx build --load when secrets/ssh set, got: %s", cmdStr)
	}

	// Verify ~ and relative path expansion + id-based override precedence (workspace < service < CLI).
	canonWS, err := canonicalPath(ws)
	if err != nil {
		t.Fatal(err)
	}
	wantSecrets := []string{
		"id=netrc,src=" + filepath.Join(home, ".custom-netrc"),
		"id=local_cred,src=" + filepath.Join(canonWS, "local", "cred.txt"),
		"id=gh_token,env=GITHUB_TOKEN",
		"id=cli_sec,env=CI_JOB_TOKEN",
	}
	if !slices.Equal(tgt.Secrets, wantSecrets) {
		t.Fatalf("secrets = %v, want %v", tgt.Secrets, wantSecrets)
	}
	wantSSH := []string{
		"default=" + filepath.Join(home, ".ssh", "custom_key"),
		"github=" + filepath.Join(home, ".ssh", "id_ed25519"),
	}
	if !slices.Equal(tgt.SSH, wantSSH) {
		t.Fatalf("ssh = %v, want %v", tgt.SSH, wantSSH)
	}
	for _, s := range wantSecrets {
		if !strings.Contains(cmdStr, "--secret "+s) {
			t.Errorf("command missing --secret %s:\n%s", s, cmdStr)
		}
	}
	for _, s := range wantSSH {
		if !strings.Contains(cmdStr, "--ssh "+s) {
			t.Errorf("command missing --ssh %s:\n%s", s, cmdStr)
		}
	}

	// Standalone BuildServiceImage also passes through --secret and --ssh.
	soloRep, err := BuildServiceImage(t.Context(), userDir, ImageBuildOptions{
		Secrets: []string{"id=netrc,src=~/.netrc"},
		SSH:     []string{"default"},
		DryRun:  true,
	}, locale.English, &bytes.Buffer{})
	if err != nil {
		t.Fatalf("standalone build with secrets/ssh failed: %v", err)
	}
	if len(soloRep.Targets) != 1 || len(soloRep.Targets[0].Secrets) != 1 || len(soloRep.Targets[0].SSH) != 1 {
		t.Fatalf("unexpected standalone target: %+v", soloRep.Targets)
	}

	// Invalid secret / ssh specs must fail validation.
	for _, bad := range []string{"", "src=~/.netrc", "id=,src=~/.netrc", "id=netrc,badfield"} {
		if _, _, err := normalizeBuildSecretSpec(bad, ""); err == nil {
			t.Errorf("normalizeBuildSecretSpec(%q) expected error", bad)
		}
	}
	for _, bad := range []string{"", "=~/.ssh/id_rsa", "bad spec", "default=~/.ssh/a,"} {
		if _, _, err := normalizeBuildSSHSpec(bad, ""); err == nil {
			t.Errorf("normalizeBuildSSHSpec(%q) expected error", bad)
		}
	}
}
