#!/usr/bin/env bash
set -euo pipefail

TAG="${TAG:-}"
DRY_RUN="${DRY_RUN:-0}"
NOTES_ONLY="${NOTES_ONLY:-0}"
REPO_URL="${REPO_URL:-https://github.com/goairix/cli}"
DIST_DIR="${DIST_DIR:-dist}"
CMD="${1:-}"

die() {
    echo "release.sh: $*" >&2
    exit 1
}

emit_kv() {
    local k="$1"
    local v="$2"
    if [[ -n "${GITHUB_OUTPUT:-}" ]]; then
        printf '%s=%s\n' "$k" "$v" >> "$GITHUB_OUTPUT"
    fi
    if [[ "$DRY_RUN" == "1" || -z "${GITHUB_OUTPUT:-}" ]]; then
        printf '%s=%s\n' "$k" "$v"
    fi
}

parse_and_validate_tag() {
    [[ -n "$TAG" ]] || die "TAG env var is required"

    local re='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
    if [[ ! "$TAG" =~ $re ]]; then
        die "invalid release tag format: '$TAG'"
    fi

    VERSION="$TAG"
    TITLE="goairix ${VERSION}"

    if ! git rev-parse -q --verify "refs/tags/${TAG}" >/dev/null 2>&1; then
        die "git tag '${TAG}' does not exist"
    fi

    local gomod
    gomod="$(git show "${TAG}:go.mod" 2>/dev/null || true)"
    [[ -n "$gomod" ]] || die "go.mod not found at tag '${TAG}'"
    MODULE_PATH="$(awk '$1 == "module" && !found { print $2; found=1 }' <<< "$gomod")"
    [[ -n "$MODULE_PATH" ]] || die "failed to parse module path from ${TAG}:go.mod"

    if [[ "$VERSION" == *-* ]]; then
        PRERELEASE="true"
    else
        PRERELEASE="false"
    fi

    APP_COMMIT=""
    TEMPLATE_VERSION=""
    local manifest
    manifest="$(git show "${TAG}:internal/scaffold/templates/manifest.json" 2>/dev/null || true)"
    if [[ -n "$manifest" ]]; then
        TEMPLATE_VERSION="$(awk -F'"' '/"version"[[:space:]]*:/ && !found { print $4; found=1 }' <<< "$manifest")"
        APP_COMMIT="$(awk -F'"' '/"app_commit"[[:space:]]*:/ && !found { print $4; found=1 }' <<< "$manifest")"
    fi

    # 计算 Latest：仅正式版且是全部 v* 正式版中的最高版本
    LATEST="false"
    if [[ "$PRERELEASE" == "false" ]]; then
        local highest=""
        local stable_re='^v[0-9]+\.[0-9]+\.[0-9]+$'
        local t
        while IFS= read -r t; do
            [[ -z "$t" ]] && continue
            if [[ "$t" =~ $stable_re ]]; then
                highest="$t"
                break
            fi
        done < <(git -c versionsort.suffix=- tag -l 'v*' --sort=-v:refname)
        if [[ "$highest" == "$TAG" ]]; then
            LATEST="true"
        fi
    fi

    # 计算 previous_tag：按版本号倒序找到紧邻前一个 tag；正式版只与正式版比较
    PREVIOUS_TAG=""
    local seen_current="0"
    local cand_re
    if [[ "$PRERELEASE" == "false" ]]; then
        cand_re='^v[0-9]+\.[0-9]+\.[0-9]+$'
    else
        cand_re='^v[0-9]+\.[0-9]+\.[0-9]+(-[0-9A-Za-z.-]+)?$'
    fi

    local t
    while IFS= read -r t; do
        [[ -z "$t" ]] && continue
        if [[ ! "$t" =~ $cand_re ]]; then
            continue
        fi
        if [[ "$seen_current" == "1" ]]; then
            PREVIOUS_TAG="$t"
            break
        fi
        if [[ "$t" == "$TAG" ]]; then
            seen_current="1"
        fi
    done < <(git -c versionsort.suffix=- tag -l 'v*' --sort=-v:refname)
}

generate_notes() {
    local notes_file="${NOTES_FILE:-}"
    if [[ -z "$notes_file" ]]; then
        local safe_tag="${TAG//\//-}"
        notes_file="${RUNNER_TEMP:-/tmp}/release-notes-${safe_tag}.md"
    fi
    mkdir -p "$(dirname "$notes_file")"

    local range="$TAG"
    if [[ -n "$PREVIOUS_TAG" ]]; then
        range="${PREVIOUS_TAG}..${TAG}"
    fi

    local g_feat=""
    local g_fix=""
    local g_perf=""
    local g_refactor=""
    local g_docs=""
    local g_other=""

    local cc_re='^([a-zA-Z]+)(\([^)]*\))?!?:[[:space:]]'
    local release_re='^chore\(release\):[[:space:]]'
    local line hash subj prefix entry
    while IFS= read -r line; do
        [[ -z "$line" ]] && continue
        hash="${line%%	*}"
        subj="${line#*	}"
        if [[ "$subj" =~ $release_re ]]; then
            continue
        fi
        entry="- ${subj} (${hash})"
        if [[ "$subj" =~ $cc_re ]]; then
            prefix="$(printf '%s' "${BASH_REMATCH[1]}" | tr '[:upper:]' '[:lower:]')"
        else
            prefix=""
        fi
        case "$prefix" in
            feat)     g_feat="${g_feat}${entry}"$'\n' ;;
            fix)      g_fix="${g_fix}${entry}"$'\n' ;;
            perf)     g_perf="${g_perf}${entry}"$'\n' ;;
            refactor) g_refactor="${g_refactor}${entry}"$'\n' ;;
            docs)     g_docs="${g_docs}${entry}"$'\n' ;;
            *)        g_other="${g_other}${entry}"$'\n' ;;
        esac
    done < <(git log --no-merges --format=$'%h\t%s' "$range")

    {
        echo "## 变更说明"
        echo ""
        local any="0"
        if [[ -n "$g_feat" ]]; then
            echo "### 新功能"
            echo ""
            printf '%s\n' "$g_feat"
            any="1"
        fi
        if [[ -n "$g_fix" ]]; then
            echo "### 问题修复"
            echo ""
            printf '%s\n' "$g_fix"
            any="1"
        fi
        if [[ -n "$g_perf" ]]; then
            echo "### 性能优化"
            echo ""
            printf '%s\n' "$g_perf"
            any="1"
        fi
        if [[ -n "$g_refactor" ]]; then
            echo "### 重构"
            echo ""
            printf '%s\n' "$g_refactor"
            any="1"
        fi
        if [[ -n "$g_docs" ]]; then
            echo "### 文档"
            echo ""
            printf '%s\n' "$g_docs"
            any="1"
        fi
        if [[ -n "$g_other" ]]; then
            echo "### 其他"
            echo ""
            printf '%s\n' "$g_other"
            any="1"
        fi
        if [[ "$any" == "0" ]]; then
            echo "无代码变更。"
            echo ""
        fi

        if [[ -n "$TEMPLATE_VERSION" || -n "$APP_COMMIT" ]]; then
            echo "## 版本信息"
            echo ""
            echo "- CLI 版本：\`${VERSION}\`"
            if [[ -n "$TEMPLATE_VERSION" ]]; then
                echo "- 内置模板版本：\`${TEMPLATE_VERSION}\`"
            fi
            if [[ -n "$APP_COMMIT" ]]; then
                echo "- 对齐 \`goairix/app\` 提交：\`${APP_COMMIT}\`"
            fi
            echo ""
        fi

        echo "## 安装与升级"
        echo ""
        echo "### 通过 Go 安装"
        echo ""
        echo '```bash'
        echo "go install ${MODULE_PATH}/cmd/goairix@${VERSION}"
        echo '```'
        echo ""
        echo "### 预编译二进制"
        echo ""
        echo "从下方 Assets 下载对应平台的 \`goairix-<os>-<arch>\`（Windows 为 \`goairix-windows-amd64.exe\`），并使用 \`SHA256SUMS\` 或 GitHub Attestation 校验完整性："
        echo ""
        echo '```bash'
        echo "sha256sum -c --ignore-missing SHA256SUMS"
        echo "gh attestation verify goairix-<os>-<arch> --repo goairix/cli"
        echo '```'

        if [[ -n "$PREVIOUS_TAG" ]]; then
            echo ""
            echo "**Full Changelog**: ${REPO_URL}/compare/${PREVIOUS_TAG}...${TAG}"
        fi
    } > "$notes_file"

    NOTES_FILE_OUT="$notes_file"
}

cmd_resolve() {
    parse_and_validate_tag
    generate_notes

    emit_kv "module_path" "$MODULE_PATH"
    emit_kv "version" "$VERSION"
    emit_kv "title" "$TITLE"
    emit_kv "prerelease" "$PRERELEASE"
    emit_kv "latest" "$LATEST"
    emit_kv "previous_tag" "$PREVIOUS_TAG"
    emit_kv "notes_file" "$NOTES_FILE_OUT"
}

cmd_publish() {
    parse_and_validate_tag
    local notes_file="${NOTES_FILE:-}"
    if [[ -z "$notes_file" || ! -f "$notes_file" ]]; then
        generate_notes
        notes_file="$NOTES_FILE_OUT"
    fi

    local flags=(--title "$TITLE" --notes-file "$notes_file")
    if [[ "$PRERELEASE" == "true" ]]; then
        flags+=(--prerelease --latest=false)
    elif [[ "$LATEST" == "true" ]]; then
        flags+=(--latest)
    else
        flags+=(--latest=false)
    fi

    if [[ "$NOTES_ONLY" == "1" ]]; then
        if [[ "$DRY_RUN" == "1" ]]; then
            echo "DRY_RUN: gh release edit ${TAG} ${flags[*]}"
            return 0
        fi
        gh release edit "$TAG" "${flags[@]}"
        return 0
    fi

    local assets=()
    if [[ -d "$DIST_DIR" ]]; then
        local f
        for f in "$DIST_DIR"/*; do
            if [[ -f "$f" ]]; then
                assets+=("$f")
            fi
        done
    fi

    if [[ "$DRY_RUN" == "1" ]]; then
        echo "DRY_RUN: gh release create/edit ${TAG} ${flags[*]} (${#assets[@]} assets)"
        return 0
    fi

    if ! gh release view "$TAG" --json assets --jq '.assets[].name' > "${RUNNER_TEMP:-/tmp}/assets-${TAG}.txt" 2>/dev/null; then
        gh release create "$TAG" --verify-tag "${flags[@]}" ${assets[@]+"${assets[@]}"}
        return 0
    fi

    gh release edit "$TAG" "${flags[@]}"

    local missing=()
    local file name
    for file in ${assets[@]+"${assets[@]}"}; do
        name="${file##*/}"
        if grep -Fxq -- "$name" "${RUNNER_TEMP:-/tmp}/assets-${TAG}.txt"; then
            mkdir -p "${RUNNER_TEMP:-/tmp}/published"
            gh release download "$TAG" --pattern "$name" --dir "${RUNNER_TEMP:-/tmp}/published" --clobber
            cmp "$file" "${RUNNER_TEMP:-/tmp}/published/$name"
        else
            missing+=("$file")
        fi
    done
    if (( ${#missing[@]} > 0 )); then
        gh release upload "$TAG" ${missing[@]+"${missing[@]}"}
    fi
}

cmd_warm() {
    parse_and_validate_tag
    if [[ "$DRY_RUN" == "1" ]]; then
        echo "DRY_RUN: GOPROXY=https://proxy.golang.org GOWORK=off go list -m ${MODULE_PATH}@${VERSION}"
        return 0
    fi
    local tmp
    tmp="$(mktemp -d)"
    trap 'rm -rf "$tmp"' RETURN
    if ! (cd "$tmp" && GOPROXY=https://proxy.golang.org GOWORK=off go list -m "${MODULE_PATH}@${VERSION}"); then
        echo "::warning::Failed to warm Go module proxy for ${MODULE_PATH}@${VERSION}" >&2
    fi
}

case "$CMD" in
    resolve) cmd_resolve ;;
    publish) cmd_publish ;;
    warm)    cmd_warm ;;
    *)       die "usage: $0 {resolve|publish|warm}" ;;
esac
