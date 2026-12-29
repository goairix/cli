package scaffold

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/locale"
)

// PlanUpgrade computes a safe three-way upgrade from the project's locked template pack
// to the latest template pack bundled in this CLI. Business code and deleted sample files are preserved.
func PlanUpgrade(ctx context.Context, root string) (ChangeSet, error) {
	newPack, err := EmbeddedPack()
	if err != nil {
		return ChangeSet{}, err
	}
	return planUpgradeTo(ctx, root, newPack)
}

func planUpgradeTo(ctx context.Context, root string, newPack *Pack) (ChangeSet, error) {
	c, dir, err := openPlan(root)
	if err != nil {
		return c, err
	}
	defer func() { _ = dir.Close() }()
	p, err := ReadProject(dir)
	if err != nil {
		return c, err
	}
	if p.IsAdopted() {
		return c, locale.Errorf(
			"project %s is in adopted mode (mode: adopted) without a locked template baseline; `goairix upgrade` only supports projects created by `goairix new`",
			"项目 %s 为存量纳管模式（mode: adopted），缺少模板基线锁；`goairix upgrade` 仅支持 `goairix new` 创建的标准项目",
			p.Name,
		)
	}
	if p.Template.SHA256 == newPack.Lock.SHA256 {
		c.Notes = append(c.Notes, locale.Message{
			En: fmt.Sprintf("Project %s is already on the latest template (%s).", p.Name, newPack.Lock.Version),
			Zh: fmt.Sprintf("项目 %s 已是最新模板版本（%s）。", p.Name, newPack.Lock.Version),
		})
		return c, nil
	}
	oldPack, err := ResolvePack(ctx, p.Template)
	if err != nil {
		return c, err
	}
	originals, err := oldPack.Render(p)
	if err != nil {
		return c, err
	}
	upgraded := p
	upgraded.CLIVersion = Version
	upgraded.Template = newPack.Lock
	resolved, err := newPack.Catalog.Resolve(p.Components, nil)
	if err != nil {
		return c, locale.Errorf("resolve components for %s: %w", "为 %s 解析组件失败：%w", newPack.Lock.Version, err)
	}
	upgraded.Components = resolved
	targets, err := newPack.Render(upgraded)
	if err != nil {
		return c, err
	}
	_, c.apiModule = targets["api/go.mod"]
	c.pack = newPack

	paths := map[string]bool{}
	for k := range originals {
		paths[k] = true
	}
	for k := range targets {
		paths[k] = true
	}

	var conflicts []error
	for _, k := range slices.Sorted(maps.Keys(paths)) {
		if err := ctx.Err(); err != nil {
			return c, err
		}
		before, bok := originals[k]
		after, aok := targets[k]
		if bok == aok && before.Mode == after.Mode && bytes.Equal(before.Data, after.Data) {
			continue
		}
		if privateInput(k) {
			c.Notes = append(c.Notes, locale.Message{
				En: "Template updated protected path " + k + " (not modified automatically; review manually if needed).",
				Zh: "新模板更新了受保护路径 " + k + "（未自动覆盖，请按需手动核对）。",
			})
			continue
		}
		actual, err := readState(dir, k)
		if err != nil {
			conflicts = append(conflicts, err)
			continue
		}
		// Never overwrite deleted or customized Hello business sample files or project README.md.
		if helloFile(k) {
			if !actual.Present || (bok && !sameTemplateText(actual.Data, before.Data)) {
				continue
			}
		}
		if k == "README.md" && (!actual.Present || (bok && !sameTemplateText(actual.Data, before.Data))) {
			continue
		}

		next := fileState{aok, after.Mode.Perm(), after.Data}
		switch {
		case !bok && actual.Present:
			if sameTemplateText(actual.Data, after.Data) {
				continue
			}
			conflicts = append(conflicts, fmt.Errorf("%s: new framework file already exists locally with different content", k))
			continue
		case bok && !actual.Present:
			if !aok {
				continue
			}
			c.Notes = append(c.Notes, locale.Message{
				En: "Skipped locally deleted file: " + k,
				Zh: "已跳过本地删除的文件：" + k,
			})
			continue
		case bok && !aok:
			if !sameTemplateText(actual.Data, before.Data) {
				conflicts = append(conflicts, fmt.Errorf("%s: locally edited file was removed in %s", k, newPack.Lock.Version))
				continue
			}
		case aok:
			if k == recordPath {
				// Always advance .goairix.yaml to the new template lock.
			} else if bok || (strings.HasPrefix(k, "configs/") && path.Ext(k) == ".yaml") {
				local, crlf := checkoutText(actual.Data)
				bData := before.Data
				aData := after.Data
				if crlf {
					bData, _ = checkoutText(bData)
					aData, _ = checkoutText(aData)
				}
				merged, keys, err := mergeContent(k, bData, local, aData)
				if err != nil && k == "internal/interfaces/grpc/grpc.go" && upgraded.Has("grpc-server") && targetUsesRPCV1(targets["go.mod"].Data) {
					if migrated, ok := migrateLegacyGRPCRegistry(local); ok {
						merged, keys, err = migrated, nil, nil
						c.Notes = append(c.Notes, locale.Message{
							En: "Auto-migrated internal/interfaces/grpc/grpc.go from rpc/metadata to rpc/naming (v1.0) while preserving custom service bindings.",
							Zh: "已自动将 internal/interfaces/grpc/grpc.go 从 rpc/metadata 迁移至 rpc/naming（v1.0），并保留了自定义业务服务绑定。",
						})
					}
				}
				if err != nil && k == "internal/infrastructure/migration/migration.go" && upgraded.Has("database") {
					if migrated, preserved, ok := mergeMigrationGoPreservingCustomHooks(bData, local, aData); ok {
						merged, keys, err = migrated, nil, nil
						joined := strings.Join(preserved, ", ")
						c.Notes = append(c.Notes, locale.Message{
							En: fmt.Sprintf("Preserved customized %s in internal/infrastructure/migration/migration.go; wrap with withMigrationLock(ctx, db, ...) if multi-replica PostgreSQL advisory locking is needed.", joined),
							Zh: fmt.Sprintf("已保留 internal/infrastructure/migration/migration.go 中自定义的 %s；如需多副本 PostgreSQL 迁移锁保护，请按需使用 withMigrationLock(ctx, db, ...) 包裹。", joined),
						})
					}
				}
				if err != nil {
					conflicts = append(conflicts, fmt.Errorf("%s: %w", k, err))
					continue
				}
				if crlf {
					merged = bytes.ReplaceAll(merged, []byte("\n"), []byte("\r\n"))
				}
				next.Data = merged
				for _, key := range keys {
					c.ConfigKeys = append(c.ConfigKeys, k+" "+key)
				}
			}
			if actual.Present && before.Mode == after.Mode {
				next.Mode = actual.Mode
			}
		}
		if !actual.equal(next) {
			c.files[k] = replacement{k, actual, next}
		}
	}
	// Migrate legacy goairix module add / customized gRPC service adapters from rpc/metadata (v0.x)
	// to rpc/naming (v1.x) when upgrading a grpc-server project onto rpc v1+.
	if upgraded.Has("grpc-server") && targetUsesRPCV1(targets["go.mod"].Data) {
		serviceFiles, err := listGRPCServiceFiles(dir)
		if err != nil {
			conflicts = append(conflicts, err)
		} else {
			for _, rel := range serviceFiles {
				if _, planned := c.files[rel]; planned {
					continue
				}
				actual, err := readState(dir, rel)
				if err != nil {
					conflicts = append(conflicts, err)
					continue
				}
				if !actual.Present {
					continue
				}
				local, crlf := checkoutText(actual.Data)
				migrated, changed, unresolved := migrateLegacyGRPCServiceAdapter(rel, local)
				if len(unresolved) > 0 {
					conflicts = append(conflicts, fmt.Errorf("%s: cannot auto-migrate legacy %s (%s); migrate to %s manually", rel, legacyRPCMetadataPath, strings.Join(unresolved, "; "), v1RPCNamingPath))
					continue
				}
				if !changed {
					continue
				}
				if crlf {
					migrated = bytes.ReplaceAll(migrated, []byte("\n"), []byte("\r\n"))
				}
				c.files[rel] = replacement{
					Path:   rel,
					Before: actual,
					After:  fileState{Present: true, Mode: actual.Mode, Data: migrated},
				}
				c.Notes = append(c.Notes, locale.Message{
					En: "Auto-migrated " + rel + " from " + legacyRPCMetadataPath + " to " + v1RPCNamingPath + ".",
					Zh: "已自动将 " + rel + " 从 " + legacyRPCMetadataPath + " 迁移至 " + v1RPCNamingPath + "。",
				})
			}
		}
	}

	if err := errors.Join(conflicts...); err != nil {
		return c, err
	}
	c.inputs, err = snapshot(ctx, dir, nil, c.files)
	if err != nil {
		return c, err
	}
	c.Regenerated, c.PossiblyRemoved, err = c.regeneratedPaths(dir)
	return c, err
}
