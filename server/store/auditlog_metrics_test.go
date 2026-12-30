package store_test

import (
	"errors"
	"testing"

	"codecombo/server/filestore"
	"codecombo/server/store"
)

// listFailDocStore 仅 List 恒败的 DocumentStore 假件（failDocStore 败的是
// Create——buildIndex 走读路径 List/Get，只有败 List 才能命中构建失败分支）
type listFailDocStore struct {
	store.DocumentStore
}

func (f listFailDocStore) List(kind string, opts store.ListOpts) ([]string, int, error) {
	return nil, 0, errors.New("list failed (injected)")
}

// 审计索引构建计量测试（P-20261223-8 S5）：buildIndex 计量收口——成功次数/
// 条数/耗时/时刻、失败计数。包级累计计数 → 断言用差值（与其他测试不串扰）。
func TestAuditIndexBuildMetrics(t *testing.T) {
	repo := newAuditTestStore(t)
	before := store.AuditIndexStatsSnapshot()

	for i := 0; i < 3; i++ {
		repo.Append(store.AuditEvent{
			Action: store.AuditUnlock, Result: store.AuditResultSuccess,
		})
	}
	if err := repo.WarmIndex(); err != nil {
		t.Fatalf("warm: %v", err)
	}
	after := store.AuditIndexStatsSnapshot()
	if after.Builds != before.Builds+1 {
		t.Fatalf("builds = %d, want %d+1", after.Builds, before.Builds)
	}
	if after.LastEntries != 3 {
		t.Fatalf("lastEntries = %d, want 3 (staging 合并与键快照去重后恰为盘面条数)", after.LastEntries)
	}
	if after.LastBuildAt == "" {
		t.Fatal("lastBuildAt must be stamped")
	}

	// 失败路径：List 恒败 → WarmIndex 报错 → 失败计数+1
	failRepo := store.NewAuditLogRepo(listFailDocStore{DocumentStore: filestore.New(t.TempDir())})
	if err := failRepo.WarmIndex(); err == nil {
		t.Fatal("warm against a failing store must error")
	}
	failed := store.AuditIndexStatsSnapshot()
	if failed.BuildFailures != before.BuildFailures+1 {
		t.Fatalf("buildFailures = %d, want %d+1", failed.BuildFailures, before.BuildFailures)
	}
	// 失败不改写成功侧的 last*（最近一次「成功构建」的口径不被动摇）
	if failed.LastEntries != after.LastEntries || failed.LastBuildAt != after.LastBuildAt {
		t.Fatalf("failed build must not overwrite last success stats: %+v vs %+v", failed, after)
	}
}
