## 变更摘要 / Summary

<!-- 简述本 PR 解决的问题、核心设计思路与用户可见变化 -->

- 

## 关联 Issue / Related Issues

<!-- 如 Fixes #123 或 Relates to #456 -->

## 验证清单 / Checklist

- [ ] 已运行 `make vet` 与 `make lint`（`0 issues`）
- [ ] 已运行 `make test-race`（全部通过）
- [ ] 如涉及 `stack` / `skill` / `scaffold` 变更，已运行 `GOWORK=off go test -count=1 ./tests/stack/...`
- [ ] 如涉及跨平台路径、进程或文件系统逻辑，已验证 `GOOS=windows GOARCH=amd64 go build ./...`
- [ ] 如新增或修改了命令 / 标志，已同步更新 `internal/cli/commands.go`、帮助文案与补全测试
- [ ] 如新增或修改了 `--json` 输出，已同步更新 `internal/cli/json_contract_test.go` 与 `docs/compatibility.md`
- [ ] 如修改了模板文件，已确认 `make check-app-drift` 零漂移
