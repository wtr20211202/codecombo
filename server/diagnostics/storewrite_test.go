package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// 存储写延迟探针测试（P-20261223-8 S5）：聚合/慢样本环/审计索引注入/渲染逐面对账
// （filestore 侧钩子触达另有 filestore 包内的探针测试，两包各自钉）。
func TestRecordStoreWriteAggregation(t *testing.T) {
	ResetStoreWriteForTesting()
	t.Cleanup(ResetStoreWriteForTesting)

	RecordStoreWrite("uistate", 5*time.Millisecond, false)
	RecordStoreWrite("uistate", 10*time.Millisecond, false)
	RecordStoreWrite("uistate", 30*time.Millisecond, true) // 失败也入聚合
	RecordStoreWrite("settings", 200*time.Millisecond, false)

	doc := StoreWriteSnapshot()
	if doc.Count != 4 || len(doc.Kinds) != 2 {
		t.Fatalf("count=%d kinds=%d, want 4/2", doc.Count, len(doc.Kinds))
	}
	// 按 totalMs 降序：settings(200) 在前
	if doc.Kinds[0].Kind != "settings" || doc.Kinds[0].MaxMS != 200 {
		t.Fatalf("kinds order wrong: %+v", doc.Kinds)
	}
	var ui *StoreWriteKindStats
	for i := range doc.Kinds {
		if doc.Kinds[i].Kind == "uistate" {
			ui = &doc.Kinds[i]
		}
	}
	if ui == nil || ui.Writes != 3 || ui.Errors != 1 || ui.TotalMS != 45 || ui.AvgMS != 15 || !ui.Relaxed {
		t.Fatalf("uistate agg wrong: %+v", ui)
	}
	// ≥100ms 慢样本：只有 settings 那条
	if len(doc.Slow) != 1 || doc.Slow[0].Kind != "settings" || doc.Slow[0].DurationMS != 200 {
		t.Fatalf("slow samples wrong: %+v", doc.Slow)
	}
	if doc.AuditIndex != nil {
		t.Fatalf("no provider wired: auditIndex must be absent")
	}
}

func TestStoreWriteSlowRingCap(t *testing.T) {
	ResetStoreWriteForTesting()
	t.Cleanup(ResetStoreWriteForTesting)

	for i := 0; i < storeWriteSlowRingCap+7; i++ {
		RecordStoreWrite("settings", storeWriteSlowThreshold+time.Duration(i)*time.Millisecond, false)
	}
	doc := StoreWriteSnapshot()
	if len(doc.Slow) != storeWriteSlowRingCap || doc.SlowCapped != 7 {
		t.Fatalf("ring len=%d capped=%d, want %d/7", len(doc.Slow), doc.SlowCapped, storeWriteSlowRingCap)
	}
	// 覆盖式语义：环里最旧的是第 8 条（7 条被挤出）
	if doc.Slow[0].DurationMS != (storeWriteSlowThreshold + 7*time.Millisecond).Milliseconds() {
		t.Fatalf("oldest kept sample wrong: %+v", doc.Slow[0])
	}
}

func TestStoreWriteAuditIndexProvider(t *testing.T) {
	ResetStoreWriteForTesting()
	t.Cleanup(ResetStoreWriteForTesting)

	SetStoreWriteAuditIndexProvider(func() any {
		return AuditIndexStatsFixture{Builds: 2, LastBuildMS: 120, LastEntries: 500}
	})
	doc := StoreWriteSnapshot()
	if doc.AuditIndex == nil {
		t.Fatal("wired provider must surface in the snapshot")
	}
	if !strings.Contains(renderStoreWriteJSON(), `"auditIndex"`) {
		t.Fatalf("render missing auditIndex section:\n%s", renderStoreWriteJSON())
	}
}

// AuditIndexStatsFixture 诊断侧注入的假象（真值来自 store.AuditIndexStatsSnapshot，
// 其计量在 store 包内测试——本包不 import store，注入面 any 语义）
type AuditIndexStatsFixture struct {
	Builds      int64 `json:"builds"`
	LastBuildMS int64 `json:"lastBuildMs"`
	LastEntries int   `json:"lastEntries"`
}
