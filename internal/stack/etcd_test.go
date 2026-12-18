package stack

import (
	"strings"
	"testing"

	"gopkg.in/yaml.v3"
)

func TestMergeMissingEtcdYAML(t *testing.T) {
	t.Run("empty-initializes-with-baseline", func(t *testing.T) {
		baseline := []byte("app:\n  name: passport\nlog:\n  level: info\n")
		merged, changed, err := mergeMissingEtcdYAML(nil, baseline)
		if err != nil {
			t.Fatal(err)
		}
		if !changed || string(merged) != string(baseline) {
			t.Fatalf("expected baseline initialization, changed=%v merged=%q", changed, string(merged))
		}
	})

	t.Run("no-missing-keys-does-not-modify-etcd", func(t *testing.T) {
		existing := []byte(`# edited in etcd-manager
app:
  name: passport
log:
  level: debug
auth:
  jwt:
    secret: custom-etcd-secret
routes:
  - name: passport
    prefix: /api/passport
    middleware:
      auth:
        mode: required
`)
		baseline := []byte(`app:
  name: passport
log:
  level: info
auth:
  jwt:
    secret: default-local-secret
routes:
  - name: passport
    prefix: /api/passport
    middleware:
      auth:
        mode: none
`)
		merged, changed, err := mergeMissingEtcdYAML(existing, baseline)
		if err != nil {
			t.Fatal(err)
		}
		if changed {
			t.Fatalf("expected changed=false when no keys are missing, got:\n%s", string(merged))
		}
		if string(merged) != string(existing) {
			t.Fatalf("existing YAML should remain unchanged")
		}
	})

	t.Run("adds-only-missing-top-level-and-nested-keys", func(t *testing.T) {
		existing := []byte(`# manual etcd comment
app:
  name: passport
log:
  level: debug
auth:
  jwt:
    secret: custom-etcd-secret
empty_section: {}
`)
		baseline := []byte(`app:
  name: passport
  env: dev
log:
  level: info
  format: json
auth:
  jwt:
    secret: default-local-secret
    refresh_ttl: 168h
empty_section:
  enabled: true
sms:
  provider: aliyun
  timeout: 5s
`)
		merged, changed, err := mergeMissingEtcdYAML(existing, baseline)
		if err != nil {
			t.Fatal(err)
		}
		if !changed {
			t.Fatal("expected changed=true when baseline has missing keys")
		}
		text := string(merged)
		if !strings.Contains(text, "# manual etcd comment") {
			t.Errorf("expected existing YAML comment to be preserved:\n%s", text)
		}

		var doc map[string]any
		if err := yaml.Unmarshal(merged, &doc); err != nil {
			t.Fatalf("merged YAML invalid: %v\n%s", err, text)
		}
		appMap := doc["app"].(map[string]any)
		if appMap["name"] != "passport" || appMap["env"] != "dev" {
			t.Errorf("unexpected app map: %+v", appMap)
		}
		logMap := doc["log"].(map[string]any)
		if logMap["level"] != "debug" || logMap["format"] != "json" {
			t.Errorf("log.level should remain debug and log.format added, got: %+v", logMap)
		}
		jwtMap := doc["auth"].(map[string]any)["jwt"].(map[string]any)
		if jwtMap["secret"] != "custom-etcd-secret" || jwtMap["refresh_ttl"] != "168h" {
			t.Errorf("auth.jwt.secret should remain custom and refresh_ttl added, got: %+v", jwtMap)
		}
		emptyMap := doc["empty_section"].(map[string]any)
		if emptyMap["enabled"] != true {
			t.Errorf("expected empty_section.enabled=true added, got: %+v", emptyMap)
		}
		smsMap := doc["sms"].(map[string]any)
		if smsMap["provider"] != "aliyun" || smsMap["timeout"] != "5s" {
			t.Errorf("expected sms section added, got: %+v", smsMap)
		}
	})

	t.Run("preserves-explicit-null-or-scalar-over-baseline-map", func(t *testing.T) {
		existing := []byte("feature: null\n")
		baseline := []byte("feature:\n  enabled: true\n")
		_, changed, err := mergeMissingEtcdYAML(existing, baseline)
		if err != nil {
			t.Fatal(err)
		}
		if changed {
			t.Fatal("explicit null key in etcd must not be overwritten by baseline map")
		}
	})

	t.Run("rejects-corrupt-existing-yaml-without-overwriting", func(t *testing.T) {
		existing := []byte("not: [valid: yaml")
		baseline := []byte("app:\n  name: demo\n")
		if _, _, err := mergeMissingEtcdYAML(existing, baseline); err == nil {
			t.Fatal("expected parse error for corrupt etcd YAML")
		}
	})
}
