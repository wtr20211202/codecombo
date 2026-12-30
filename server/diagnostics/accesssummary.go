package diagnostics

import (
	"encoding/json"
	"math"
	"sort"
	"time"
)

// 访问日志自动摘要（P-20261223-8 S6）：单遍日志扫描（loganalysis.go 的同一次
// parseGinLine）顺手聚合出 state/access-summary.json——按路由模板的分位数
// （p50/p95/p99/max）、≥8 秒请求清单、「冻结事件」识别（平时中位 <5ms 的路由
// 在某个 1 分钟窗里成批 ≥5 秒）、每分钟 WS 连接数与短命连接占比、诊断导出
// 端点 409/429 计数与最长耗时。
//
// 与既有 routes.json 的分工（README 同口径）：routes.json 是**进程内 24 小时**
// 的 count/totalMs/maxMs/avg（重启即失）；本文件的差异价值是**跨重启的多日**
// 分位数、冻结事件识别与 WS 抖动——那两千多行临时分析脚本的方法就此内建。
//
// 体积纪律：分位数基于每路由 ≤accessDistSample 的蓄水样本（unbiased，
// Note 注明估计口径）；≥8s 清单/冻结事件/WS 分钟表各有硬上限——扫描的是
// 天级日志，聚合面不随行数无界增长。

const (
	// accessMaxRoutes 聚合路由键上限（超出记 dropped，不再入榜）
	accessMaxRoutes = 128
	// accessDistSample 每路由蓄水样本容量（分位数估计的样本基础）
	accessDistSample = 2048
	// accessSlow8Cap ≥8 秒清单上限（超出丢最旧，计数浮出）
	accessSlow8Cap = 200
	// accessFreezeCap 冻结事件清单上限
	accessFreezeCap = 20
	// accessFreezeBatch 同一「1 分钟窗 × 路由」≥5 秒请求数达到该值即成批
	accessFreezeBatch = 3
	// accessWSMinuteCap WS 每分钟计数表的条目上限（14 天分钟数；超出丢新）
	accessWSMinuteCap = 20160
	// accessShortWS 短命连接阈值（<60s 的 WS 连接）
	accessShortWS = time.Minute
	// accessFreezeDur 冻结事件的单请求时长下限（≥5s）
	accessFreezeDur = 5 * time.Second
	// accessSlow8Dur ≥8 秒清单阈值（与任务书口径一致）
	accessSlow8Dur = 8 * time.Second
	// accessMinuteLayout 分钟窗键格式
	accessMinuteLayout = "2006-01-02T15:04"
)

// routeAccess 单路由聚合（时长蓄水样本 + WS 计数）
type routeAccess struct {
	count     int64
	wsCount   int64
	sample    []int64 // 时长蓄水样本（毫秒）
	seen      int64   // 已见非 WS 请求总数（蓄水分母）
	sumMS     int64   // 非 WS 时长合计（avg 口径）
	freezeWin map[string]int
}

// accessSlowRow ≥8 秒清单行（与 slow-requests.txt 同源字段，JSON 形态）
type accessSlowRow struct {
	CompletedAt string `json:"completedAt"`
	DurationMS  int64  `json:"durationMs"`
	Status      int    `json:"status"`
	Method      string `json:"method"`
	Route       string `json:"route"`
	RID         string `json:"rid,omitempty"`
	ClientIP    string `json:"clientIp,omitempty"`
	File        string `json:"file,omitempty"`
}

// accessRouteSummary 路由分位摘要行
type accessRouteSummary struct {
	Route       string `json:"route"`
	Count       int64  `json:"count"`
	WSCount     int64  `json:"wsCount,omitempty"`
	P50MS       int64  `json:"p50Ms"`
	P95MS       int64  `json:"p95Ms,omitempty"`
	P99MS       int64  `json:"p99Ms,omitempty"`
	MaxMS       int64  `json:"maxMs,omitempty"`
	AvgMS       int64  `json:"avgMs,omitempty"`
	SampleCount int    `json:"sampleCount"`
}

// accessWS 每分钟 WS 连接数与短命占比
type accessWS struct {
	Connections     int64   `json:"connections"`
	ShortLived      int64   `json:"shortLived"`
	ShortRatio      float64 `json:"shortRatio"`
	PeakMinute      string  `json:"peakMinute,omitempty"`
	PeakMinuteConns int64   `json:"peakMinuteConns,omitempty"`
	MinutesCapped   bool    `json:"minutesCapped,omitempty"`
	Note            string  `json:"note,omitempty"`
}

// accessDiagExport 诊断导出端点的摩擦面（409 单飞闸 / 429 冷却）
type accessDiagExport struct {
	Conflict409    int64 `json:"conflict409,omitempty"`
	RateLimited429 int64 `json:"rateLimited429,omitempty"`
	MaxDurationMS  int64 `json:"maxDurationMs,omitempty"`
}

// accessFreezeEvent 冻结事件（平时 <5ms 中位的路由在某分钟窗成批 ≥5s）
type accessFreezeEvent struct {
	Route     string `json:"route"`
	Window    string `json:"window"`
	CountSlow int    `json:"countSlow"`
}

// accessSummaryDoc state/access-summary.json 顶层结构
type accessSummaryDoc struct {
	GeneratedAt   string               `json:"generatedAt"`
	Status        string               `json:"status"` // ok | skipped
	Reason        string               `json:"reason,omitempty"`
	GinLines      int64                `json:"ginLines"`
	Parsed        int64                `json:"parsed"`
	Unparsed      int64                `json:"unparsed"`
	Routes        []accessRouteSummary `json:"routes"`
	RoutesDropped int64                `json:"routesDropped,omitempty"`
	Slow8         []accessSlowRow      `json:"slow8,omitempty"`
	Slow8Capped   int64                `json:"slow8Capped,omitempty"`
	Freeze        []accessFreezeEvent  `json:"freezeEvents,omitempty"`
	FreezeNote    string               `json:"freezeNote,omitempty"`
	WS            accessWS             `json:"ws"`
	DiagExport    accessDiagExport     `json:"diagnosticsExport"`
	Note          string               `json:"note"`
}

// observeAccessRequest 每条解析成功的 GIN 行调一次（scanSegment 的 gin 分支）。
// 聚合面全部有界：路由键 ≤accessMaxRoutes、蓄水 ≤accessDistSample、
// ≥8s 清单 ≤accessSlow8Cap、WS 分钟表 ≤accessWSMinuteCap。
func (a *analyzer) observeAccessRequest(sr slowRequest) {
	dMS := sr.duration.Milliseconds()
	minute := sr.completedAt.Format(accessMinuteLayout)

	// WS 连接（status 101）：gin 的时长=handler 生命周期=连接生命周期——
	// 与 routes.go 同判「WS 只计次不计时长」，不进分位数分布
	if sr.status == 101 {
		a.wsConn.connections++
		if sr.duration < accessShortWS {
			a.wsConn.shortLived++
		}
		if len(a.wsMinute) < accessWSMinuteCap {
			a.wsMinute[minute]++
		} else {
			a.wsMinuteCapped = true
		}
		if acc := a.routeOf(sr.route); acc != nil {
			acc.wsCount++
		}
		return
	}

	if acc := a.routeOf(sr.route); acc != nil {
		acc.count++
		acc.sumMS += dMS
		// 蓄水采样（Algorithm R）：样本容量固定、对全量无偏
		acc.seen++
		if len(acc.sample) < accessDistSample {
			acc.sample = append(acc.sample, dMS)
		} else if idx := a.rng.Int63n(acc.seen); idx < int64(accessDistSample) {
			acc.sample[idx] = dMS
		}
		if dMS >= accessFreezeDur.Milliseconds() {
			if acc.freezeWin == nil {
				acc.freezeWin = map[string]int{}
			}
			acc.freezeWin[minute]++
		}
	}
	if dMS >= accessSlow8Dur.Milliseconds() {
		row := accessSlowRow{
			CompletedAt: sr.completedAt.Format("2006-01-02T15:04:05.000"),
			DurationMS:  dMS, Status: sr.status, Method: sr.method,
			Route: sr.route, RID: sr.rid, ClientIP: sr.clientIP, File: sr.file,
		}
		if len(a.slow8) >= accessSlow8Cap {
			copy(a.slow8, a.slow8[1:])
			a.slow8[accessSlow8Cap-1] = row
			a.slow8Capped++
		} else {
			a.slow8 = append(a.slow8, row)
		}
	}
	// 诊断导出摩擦面：409（单飞闸在途）/429（冷却中）计数 + 该端点最长一次
	// 耗时（含成功导出——长导出正是占闸引发后续 409 的原因，只统计被拒的两态
	// 会把「谁占住了闸」藏起来）
	if sr.route == diagExportRoute {
		if sr.status == 409 {
			a.diagExport.Conflict409++
		} else if sr.status == 429 {
			a.diagExport.RateLimited429++
		}
		if dMS > a.diagExport.MaxDurationMS {
			a.diagExport.MaxDurationMS = dMS
		}
	}
}

// routeOf 路由聚合位（键满丢弃并计数——冷门路由被挤掉不影响热路由的分位数）
func (a *analyzer) routeOf(route string) *routeAccess {
	acc, ok := a.routes[route]
	if !ok {
		if len(a.routes) >= accessMaxRoutes {
			a.routesDropped++
			return nil
		}
		acc = &routeAccess{}
		a.routes[route] = acc
	}
	return acc
}

// percentileIndex 最近秩百分位的索引：ceil(pct*n)-1（n 个样本的第 k 名）。
// n=3 的 p95 → 第 3 名；n=20 的 p95 → 第 19 名——小样本不假装有插值精度
func percentileIndex(n int, pct float64) int {
	idx := int(math.Ceil(pct*float64(n))) - 1
	if idx < 0 {
		idx = 0
	}
	if idx >= n {
		idx = n - 1
	}
	return idx
}

// percentileOf 已排序样本的百分位（最近秩口径）
func percentileOf(sorted []int64, pct float64) int64 {
	if len(sorted) == 0 {
		return 0
	}
	return sorted[percentileIndex(len(sorted), pct)]
}

// buildAccessSummary 聚合 → 文档（分位数=蓄水样本估计，Note 注明口径）
func (a *analyzer) buildAccessSummary(now time.Time) accessSummaryDoc {
	doc := accessSummaryDoc{
		GeneratedAt: now.Format(time.RFC3339),
		GinLines:    a.ginLines,
		Parsed:      a.slowParsed,
		Unparsed:    a.slowUnparsed,
		Routes:      []accessRouteSummary{},
		WS:          accessWS{Note: "status=101 lines; gin's logged latency for a WS upgrade is the whole connection lifetime (the line is written when the connection closes), so short-lived = <60s"},
		DiagExport:  a.diagExport,
		Note: "access-log percentiles per route template (c.FullPath-like templating: UUID/16hex/digits/long tokens -> :id). " +
			"p50/p95/p99 are reservoir-sampled estimates (" + itoa(accessDistSample) + " samples per route, unbiased over the analysed window); " +
			"max/avg are exact. freezeEvents = routes whose overall median is <5ms but had >=3 requests >=5s inside one 1-minute window. " +
			"Cross-restart counterpart of state/routes.json (in-process 24h count/totalMs/maxMs/avg); " +
			"query strings are DROPPED at parse time and no raw path is ever recorded",
	}
	if a.ginLines == 0 {
		doc.Status = "skipped"
		doc.Reason = "no [GIN] access-log lines in the analysed window (empty logs, or format drift — see unparsed counters in slow-requests.txt)"
		return doc
	}
	doc.Status = "ok"

	type rowPair struct {
		route string
		acc   *routeAccess
	}
	pairs := make([]rowPair, 0, len(a.routes))
	for route, acc := range a.routes {
		pairs = append(pairs, rowPair{route, acc})
	}
	// 按非 WS 请求量降序（分位数视图先看热路由），并列按路由字典序稳定次序
	sort.Slice(pairs, func(i, j int) bool {
		if pairs[i].acc.count != pairs[j].acc.count {
			return pairs[i].acc.count > pairs[j].acc.count
		}
		return pairs[i].route < pairs[j].route
	})
	doc.RoutesDropped = a.routesDropped
	for _, p := range pairs {
		sorted := append([]int64(nil), p.acc.sample...)
		sort.Slice(sorted, func(i, j int) bool { return sorted[i] < sorted[j] })
		row := accessRouteSummary{
			Route:       p.route,
			Count:       p.acc.count,
			WSCount:     p.acc.wsCount,
			P50MS:       percentileOf(sorted, 0.50),
			P95MS:       percentileOf(sorted, 0.95),
			P99MS:       percentileOf(sorted, 0.99),
			SampleCount: len(sorted),
		}
		if n := len(sorted); n > 0 {
			row.MaxMS = sorted[n-1]
		}
		if p.acc.count > 0 {
			row.AvgMS = p.acc.sumMS / p.acc.count
		}
		doc.Routes = append(doc.Routes, row)
	}

	doc.Slow8 = append([]accessSlowRow(nil), a.slow8...)
	doc.Slow8Capped = a.slow8Capped

	// 冻结事件：整体中位 <5ms 的路由在某分钟窗 ≥accessFreezeBatch 条 ≥5s
	for _, p := range pairs {
		if len(p.acc.sample) == 0 {
			continue
		}
		if percentileOf(mustSortedCopy(p.acc.sample), 0.50) >= 5 {
			continue // 平时中位 ≥5ms 的路由不算冻结（本来就是慢路由）
		}
		for win, n := range p.acc.freezeWin {
			if n < accessFreezeBatch {
				continue
			}
			doc.Freeze = append(doc.Freeze, accessFreezeEvent{Route: p.route, Window: win, CountSlow: n})
		}
	}
	sort.Slice(doc.Freeze, func(i, j int) bool {
		if doc.Freeze[i].Window != doc.Freeze[j].Window {
			return doc.Freeze[i].Window < doc.Freeze[j].Window
		}
		return doc.Freeze[i].Route < doc.Freeze[j].Route
	})
	if len(doc.Freeze) > accessFreezeCap {
		doc.FreezeNote = "capped at " + itoa(accessFreezeCap) + " earliest events (" + itoa(len(doc.Freeze)) + " total)"
		doc.Freeze = doc.Freeze[:accessFreezeCap]
	}

	// WS：连接数 / 短命占比 / 峰值分钟
	ws := &doc.WS
	ws.Connections = a.wsConn.connections
	ws.ShortLived = a.wsConn.shortLived
	if ws.Connections > 0 {
		ws.ShortRatio = float64(ws.ShortLived) / float64(ws.Connections)
	}
	for minute, n := range a.wsMinute {
		if n > ws.PeakMinuteConns {
			ws.PeakMinuteConns = n
			ws.PeakMinute = minute
		}
	}
	ws.MinutesCapped = a.wsMinuteCapped
	return doc
}

// mustSortedCopy 样本排序副本（冻结判定的中位数复核）
func mustSortedCopy(src []int64) []int64 {
	out := append([]int64(nil), src...)
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	return out
}

// renderAccessSummaryJSON state/access-summary.json 渲染
func renderAccessSummaryJSON(a *analyzer, now time.Time) string {
	doc := a.buildAccessSummary(now)
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// diagExportRoute 诊断导出端点的路由模板字面量（该路由无参数段，模板=原样）
const diagExportRoute = "/api/system/diagnostics/export"
