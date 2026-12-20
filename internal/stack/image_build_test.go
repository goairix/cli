package stack

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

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
}
