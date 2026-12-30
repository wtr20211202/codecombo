package diagnostics

import (
	"encoding/json"
	"sort"
	"sync"
	"time"
)

// 存储写延迟探针（P-20261223-8 S5）：filestore 的 atomicWrite 此前零计时——
// 「存储层一次写盘多久」只能拿 /api/ui-state 的请求耗时代替。计时钩子在
// filestore.writeDocTimed（唯一收口）按 kind 上报（组合根桥接：filestore 不
// import diagnostics），本文件聚合：每 kind 次数/错误数/总时长/最大值 + ≥100ms
// 慢样本环（100 条）；审计仓库索引规模（构建次数/耗时/条数）经组合根注入一并
// 入内——「审计列表为什么慢」直接看索引刚不刚重建过。
//
// 口径注记：durable 档含 rename 前 fsync（用户虚拟机磁盘忙时单次写可数秒），
// uistate/uisnap 放宽档跳过 fsync 天然更快——kind 维度聚合让两档各归各位，
// Relaxed 标记注明档位。慢样本阈值 100ms 与任务书一致。

const (
	// storeWriteSlowThreshold 慢样本入环阈值
	storeWriteSlowThreshold = 100 * time.Millisecond
	// storeWriteSlowRingCap 慢样本环容量
	storeWriteSlowRingCap = 100
)

// StoreWriteKindStats 单 kind 聚合行
type StoreWriteKindStats struct {
	Kind   string `json:"kind"`
	Writes int64  `json:"writes"`
	// Errors 写失败次数（写失败是最重要的慢写信号）
	Errors  int64 `json:"errors,omitempty"`
	TotalMS int64 `json:"totalMs"`
	MaxMS   int64 `json:"maxMs,omitempty"`
	AvgMS   int64 `json:"avgMs,omitempty"`
	// Relaxed 放宽持久档（uistate/uisnap——fsync 跳过，延迟口径与 durable 档不同）
	Relaxed bool `json:"relaxed,omitempty"`
}

// StoreWriteSample 一条慢写样本
type StoreWriteSample struct {
	At         string `json:"at"`
	Kind       string `json:"kind"`
	DurationMS int64  `json:"durationMs"`
	Failed     bool   `json:"failed,omitempty"`
}

// StoreWriteDoc state/store-write.json 顶层结构
type StoreWriteDoc struct {
	GeneratedAt string                `json:"generatedAt"`
	Count       int                   `json:"count"`
	Kinds       []StoreWriteKindStats `json:"kinds"`
	Slow        []StoreWriteSample    `json:"slowSamples,omitempty"`
	SlowCapped  int64                 `json:"slowCapped,omitempty"`
	// AuditIndex 审计仓库索引规模（注入面；nil=未装配——CLI 形态/组合根未桥接）
	AuditIndex any    `json:"auditIndex,omitempty"`
	Note       string `json:"note"`
}

type storeWriteKindAgg struct {
	writes  int64
	errors  int64
	totalMS int64
	maxMS   int64
}

var storeWriteStats struct {
	mu            sync.Mutex
	kinds         map[string]*storeWriteKindAgg
	slow          []StoreWriteSample
	slowCapped    int64
	auditProvider func() any
}

// SetStoreWriteAuditIndexProvider 组合根注入审计索引规模读取口（store 包的
// AuditIndexStatsSnapshot——叶子包不 import store，桥接在 app 生命周期）
func SetStoreWriteAuditIndexProvider(p func() any) {
	storeWriteStats.mu.Lock()
	defer storeWriteStats.mu.Unlock()
	storeWriteStats.auditProvider = p
}

// RecordStoreWrite filestore 计时钩子的收口（热路径成本：一次 map 查找 + 几个
// 字段累加；仅 ≥100ms 样本才进环。每 kind 单独聚合——uistate 放宽档的高频
// 小写不会污染 durable 档的口径）
func RecordStoreWrite(kind string, d time.Duration, failed bool) {
	ms := d.Milliseconds()
	storeWriteStats.mu.Lock()
	defer storeWriteStats.mu.Unlock()
	agg := storeWriteStats.kinds[kind]
	if agg == nil {
		if storeWriteStats.kinds == nil {
			storeWriteStats.kinds = map[string]*storeWriteKindAgg{}
		}
		agg = &storeWriteKindAgg{}
		storeWriteStats.kinds[kind] = agg
	}
	agg.writes++
	if failed {
		agg.errors++
	}
	agg.totalMS += ms
	if ms > agg.maxMS {
		agg.maxMS = ms
	}
	if d >= storeWriteSlowThreshold {
		s := StoreWriteSample{
			At:         time.Now().Format(time.RFC3339Nano),
			Kind:       kind,
			DurationMS: ms,
			Failed:     failed,
		}
		if len(storeWriteStats.slow) >= storeWriteSlowRingCap {
			copy(storeWriteStats.slow, storeWriteStats.slow[1:])
			storeWriteStats.slow[storeWriteSlowRingCap-1] = s
			storeWriteStats.slowCapped++
		} else {
			storeWriteStats.slow = append(storeWriteStats.slow, s)
		}
	}
}

// StoreWriteSnapshot 聚合快照（kinds 按 totalMs 降序——最贵的 kind 先看）
func StoreWriteSnapshot() StoreWriteDoc {
	storeWriteStats.mu.Lock()
	defer storeWriteStats.mu.Unlock()
	doc := StoreWriteDoc{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Kinds:       []StoreWriteKindStats{},
		Note: "filestore atomicWrite latency per kind (tmp write + fsync + rename; relaxed kinds " +
			"uistate/uisnap skip fsync and are naturally faster — do not compare across kinds). " +
			"Slow samples are >=100ms only. auditIndex = audit repository in-memory index build stats " +
			"(a recent rebuild means the first list/count reads paid for it). Empty kinds = no store " +
			"writes recorded yet in this process lifetime",
	}
	total := int64(0)
	for k, agg := range storeWriteStats.kinds {
		row := StoreWriteKindStats{
			Kind: k, Writes: agg.writes, Errors: agg.errors,
			TotalMS: agg.totalMS, MaxMS: agg.maxMS,
			Relaxed: isRelaxedDurabilityKind(k),
		}
		if agg.writes > 0 {
			row.AvgMS = agg.totalMS / agg.writes
		}
		doc.Kinds = append(doc.Kinds, row)
		total += agg.writes
	}
	doc.Count = int(total)
	sort.Slice(doc.Kinds, func(i, j int) bool {
		if doc.Kinds[i].TotalMS != doc.Kinds[j].TotalMS {
			return doc.Kinds[i].TotalMS > doc.Kinds[j].TotalMS
		}
		return doc.Kinds[i].Kind < doc.Kinds[j].Kind
	})
	doc.Slow = append(doc.Slow, storeWriteStats.slow...)
	doc.SlowCapped = storeWriteStats.slowCapped
	if storeWriteStats.auditProvider != nil {
		doc.AuditIndex = storeWriteStats.auditProvider()
	}
	return doc
}

// relaxedDurabilityKindsDiag 放宽持久档 kind 清单的展示用镜像（唯二：
// uistate/uisnap——server/filestore/filestore.go relaxedDurabilityKinds 同名单
// 注释互指，增删时两处同改；原表由 filestore 侧 TestRelaxedDurabilityKindsNail
// 钉子测试守门，本镜像只服务 Relaxed 标记，不参与行为判定）
var relaxedDurabilityKindsDiag = map[string]bool{"uistate": true, "uisnap": true}

func isRelaxedDurabilityKind(k string) bool { return relaxedDurabilityKindsDiag[k] }

// renderStoreWriteJSON state/store-write.json 渲染
func renderStoreWriteJSON() string {
	buf, err := json.MarshalIndent(StoreWriteSnapshot(), "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// ResetStoreWriteForTesting 清空聚合（仅测试用）
func ResetStoreWriteForTesting() {
	storeWriteStats.mu.Lock()
	storeWriteStats.kinds = nil
	storeWriteStats.slow = nil
	storeWriteStats.slowCapped = 0
	storeWriteStats.auditProvider = nil
	storeWriteStats.mu.Unlock()
}
