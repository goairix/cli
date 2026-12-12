#!/usr/bin/env bash
set -euo pipefail

SCRIPT_DIR="$(cd "$(dirname "$0")" && pwd)"
RELEASE_SH="${SCRIPT_DIR}/release.sh"

TMP_ROOT="$(mktemp -d)"
trap 'rm -rf "$TMP_ROOT"' EXIT

pass() { echo "PASS: $1"; }
fail() { echo "FAIL: $1" >&2; exit 1; }

assert_eq() {
    local actual="$1" expected="$2" msg="$3"
    [[ "$actual" == "$expected" ]] && pass "$msg" || fail "$msg: got '$actual', want '$expected'"
}

assert_contains() {
    local haystack="$1" needle="$2" msg="$3"
    [[ "$haystack" == *"$needle"* ]] && pass "$msg" || fail "$msg: missing '$needle'"
}

assert_not_contains() {
    local haystack="$1" needle="$2" msg="$3"
    [[ "$haystack" != *"$needle"* ]] && pass "$msg" || fail "$msg: unexpected '$needle'"
}

get_kv() {
    printf '%s\n' "$1" | awk -F= -v k="$2" '$1 == k { sub(/^[^=]*=/, ""); print; exit }'
}

REPO="${TMP_ROOT}/repo"
mkdir -p "${REPO}/internal/scaffold/templates"
git -C "$REPO" init -q
git -C "$REPO" config user.email "test@example.com"
git -C "$REPO" config user.name "Test User"

cat > "${REPO}/go.mod" <<'EOF'
module github.com/goairix/cli

go 1.26.11
EOF

cat > "${REPO}/internal/scaffold/templates/manifest.json" <<'EOF'
{
  "format": 3,
  "version": "v0.10.0",
  "app_commit": "e722f190affc12083804279be51495ef882a0108"
}
EOF

git -C "$REPO" add .
git -C "$REPO" commit -q -m "feat: initial release"
git -C "$REPO" tag v0.10.0

echo "// feat" >> "${REPO}/a.go"
git -C "$REPO" add a.go
git -C "$REPO" commit -q -m "feat(stack): add local dev middlewares"

echo "// fix" >> "${REPO}/a.go"
git -C "$REPO" add a.go
git -C "$REPO" commit -q -m "fix(cli): validate route prefix immediately"

echo "// docs" >> "${REPO}/README.md"
git -C "$REPO" add README.md
git -C "$REPO" commit -q -m "docs: update user guide"

cat > "${REPO}/internal/scaffold/templates/manifest.json" <<'EOF'
{
  "format": 3,
  "version": "v0.11.0-beta.1",
  "app_commit": "e722f190affc12083804279be51495ef882a0108"
}
EOF
git -C "$REPO" add internal/scaffold/templates/manifest.json
git -C "$REPO" commit -q -m "chore(release): 发布 CLI 和模板包 v0.11.0-beta.1"
git -C "$REPO" tag v0.11.0-beta.1

cat > "${REPO}/internal/scaffold/templates/manifest.json" <<'EOF'
{
  "format": 3,
  "version": "v0.11.0",
  "app_commit": "e722f190affc12083804279be51495ef882a0108"
}
EOF
git -C "$REPO" add internal/scaffold/templates/manifest.json
git -C "$REPO" commit -q -m "chore(release): 发布 CLI 和模板包 v0.11.0"
git -C "$REPO" tag v0.11.0

# 1. Prerelease tag
out="$(cd "$REPO" && TAG=v0.11.0-beta.1 DRY_RUN=1 bash "$RELEASE_SH" resolve)"
assert_eq "$(get_kv "$out" title)" "goairix v0.11.0-beta.1" "prerelease title"
assert_eq "$(get_kv "$out" prerelease)" "true" "prerelease flag"
assert_eq "$(get_kv "$out" latest)" "false" "prerelease latest=false"
assert_eq "$(get_kv "$out" previous_tag)" "v0.10.0" "prerelease previous_tag"

# 2. Stable tag skips prerelease in previous_tag and excludes chore(release)
out="$(cd "$REPO" && TAG=v0.11.0 DRY_RUN=1 bash "$RELEASE_SH" resolve)"
assert_eq "$(get_kv "$out" title)" "goairix v0.11.0" "stable title"
assert_eq "$(get_kv "$out" prerelease)" "false" "stable prerelease=false"
assert_eq "$(get_kv "$out" latest)" "true" "stable latest=true"
assert_eq "$(get_kv "$out" previous_tag)" "v0.10.0" "stable previous_tag skips beta"

notes="$(cat "$(get_kv "$out" notes_file)")"
assert_contains "$notes" "### 新功能" "notes has feat group"
assert_contains "$notes" "feat(stack): add local dev middlewares" "notes has feat commit"
assert_contains "$notes" "### 问题修复" "notes has fix group"
assert_contains "$notes" "fix(cli): validate route prefix immediately" "notes has fix commit"
assert_contains "$notes" "### 文档" "notes has docs group"
assert_contains "$notes" "go install github.com/goairix/cli/cmd/goairix@v0.11.0" "notes has install cmd"
assert_contains "$notes" "e722f190affc12083804279be51495ef882a0108" "notes has app_commit"
assert_contains "$notes" "/compare/v0.10.0...v0.11.0" "notes has compare link"
assert_not_contains "$notes" "chore(release):" "notes excludes release bump commit"

# 3. Dry-run publish (full & notes-only) & warm
pub="$(cd "$REPO" && TAG=v0.11.0 DRY_RUN=1 bash "$RELEASE_SH" publish)"
assert_contains "$pub" "--latest" "dry-run publish marks latest"
pub_notes="$(cd "$REPO" && TAG=v0.11.0 DRY_RUN=1 NOTES_ONLY=1 bash "$RELEASE_SH" publish)"
assert_contains "$pub_notes" "gh release edit v0.11.0" "dry-run notes-only edits release"
warm="$(cd "$REPO" && TAG=v0.11.0 DRY_RUN=1 bash "$RELEASE_SH" warm)"
assert_contains "$warm" "github.com/goairix/cli@v0.11.0" "dry-run warm module"

# 4. Resolving an older tag reads manifest from that tag, not HEAD
old_out="$(cd "$REPO" && TAG=v0.10.0 DRY_RUN=1 bash "$RELEASE_SH" resolve)"
assert_eq "$(get_kv "$old_out" latest)" "false" "older tag latest=false"
old_notes="$(cat "$(get_kv "$old_out" notes_file)")"
assert_contains "$old_notes" '内置模板版本：`v0.10.0`' "older tag reads manifest from tag"

# 5. Large manifest (>100KB) does not trigger SIGPIPE under pipefail, and mock gh publish succeeds
python3 - "${REPO}/internal/scaffold/templates/manifest.json" <<'PY'
import json, sys
p = sys.argv[1]
data = {
    "format": 3,
    "version": "v0.11.1",
    "app_commit": "e722f190affc12083804279be51495ef882a0108",
    "files": [{"source": f"f{i}.tmpl", "target": f"internal/pkg/file_{i:04d}.go", "component": "base", "mode": 420} for i in range(1500)],
}
with open(p, "w") as f:
    json.dump(data, f, indent=2)
PY
git -C "$REPO" add internal/scaffold/templates/manifest.json
git -C "$REPO" commit -q -m "chore(release): 发布 CLI 和模板包 v0.11.1"
git -C "$REPO" tag v0.11.1

MOCK_BIN="${TMP_ROOT}/bin"
MOCK_DIST="${TMP_ROOT}/dist"
MOCK_LOG="${TMP_ROOT}/gh.log"
mkdir -p "$MOCK_BIN" "$MOCK_DIST"
echo "bin-data" > "${MOCK_DIST}/goairix-linux-amd64"
echo "sha-data" > "${MOCK_DIST}/SHA256SUMS"
cat > "${MOCK_BIN}/gh" <<EOF
#!/usr/bin/env bash
printf '%s\n' "\$*" >> "${MOCK_LOG}"
if [[ "\$1" == "release" && "\$2" == "view" ]]; then
    exit 1
fi
exit 0
EOF
chmod +x "${MOCK_BIN}/gh"

for _ in 1 2 3 4 5; do
    out="$(cd "$REPO" && TAG=v0.11.1 DRY_RUN=1 bash "$RELEASE_SH" resolve)"
    assert_eq "$(get_kv "$out" version)" "v0.11.1" "large manifest resolve"
done
(cd "$REPO" && PATH="${MOCK_BIN}:${PATH}" DIST_DIR="$MOCK_DIST" TAG=v0.11.1 bash "$RELEASE_SH" publish)
gh_log="$(cat "$MOCK_LOG")"
assert_contains "$gh_log" "release create v0.11.1 --verify-tag --title goairix v0.11.1" "mock gh release create invoked"
assert_contains "$gh_log" "${MOCK_DIST}/goairix-linux-amd64" "mock gh uploads assets"

# 6. Invalid tag rejected
if (cd "$REPO" && TAG=invalid DRY_RUN=1 bash "$RELEASE_SH" resolve >/dev/null 2>&1); then
    fail "invalid tag should fail"
else
    pass "invalid tag rejected"
fi

echo "ALL RELEASE SCRIPT TESTS PASSED"
