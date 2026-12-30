package diagnostics

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// 访问日志自动摘要测试（P-20261223-8 S6）：直驱 observeAccessRequest 喂合成
// 行（不依赖真实日志文件），冻结事件/WS 占比/诊断导出摩擦面/蓄水封顶逐面对账。
func newSummaryAnalyzer(t *testing.T) *analyzer {
	t.Helper()
	a := newAnalyzer(NewRedactor(t.TempDir(), true))
	t.Cleanup(func() {}) // analyzer 无进程级状态，无需恢复
	return a
}

func TestAccessSummaryFreezeAndPercentiles(t *testing.T) {
	a := newSummaryAnalyzer(t)
	base := time.Date(2026, 12, 22, 14, 0, 0, 0, time.Local)
	route := "/api/projects/:id/files"

	// 平时：200 条 2ms（中位 <5ms）
	for i := 0; i < 200; i++ {
		a.observeAccessRequest(slowRequest{
			completedAt: base, duration: 2 * time.Millisecond,
			status: 200, method: "GET", route: route, rid: "r1",
		})
		a.ginLines++
	}
	// 冻结窗：14:05 这一分钟内 3 条 ≥5s（成批）
	freezeMin := base.Add(5 * time.Minute)
	for i := 0; i < 3; i++ {
		a.observeAccessRequest(slowRequest{
			completedAt: freezeMin.Add(time.Duration(i) * time.Second), duration: 6 * time.Second,
			status: 200, method: "GET", route: route, rid: "r2",
		})
		a.ginLines++
	}
	// 散条 ≥8s：进 slow8 清单
	a.observeAccessRequest(slowRequest{
		completedAt: base.Add(time.Hour), duration: 9 * time.Second,
		status: 200, method: "GET", route: "/api/share", rid: "r3", clientIP: "10.0.0.1", file: "logs/codecombo-x.log",
	})
	a.ginLines++

	doc := a.buildAccessSummary(base.Add(2 * time.Hour))
	if doc.Status != "ok" {
		t.Fatalf("status = %s (%s)", doc.Status, doc.Reason)
	}
	if len(doc.Routes) != 2 {
		t.Fatalf("routes = %d, want 2", len(doc.Routes))
	}
	var fast *accessRouteSummary
	for i := range doc.Routes {
		if doc.Routes[i].Route == route {
			fast = &doc.Routes[i]
		}
	}
	if fast == nil || fast.P50MS != 2 || fast.Count != 203 { // 200 常态 + 冻结窗 3 条
		t.Fatalf("fast route summary wrong: %+v", fast)
	}
	if fast.MaxMS < 5000 {
		t.Fatalf("maxMs must reflect the freeze window: %+v", fast)
	}
	if len(doc.Freeze) != 1 || doc.Freeze[0].Route != route || doc.Freeze[0].CountSlow != 3 {
		t.Fatalf("freeze events wrong: %+v", doc.Freeze)
	}
	if !strings.HasPrefix(doc.Freeze[0].Window, "2026-12-22T14:05") {
		t.Fatalf("freeze window wrong: %q", doc.Freeze[0].Window)
	}
	// fast 路由的 6s 请求不进 ≥8s 清单；9s 那条进
	if len(doc.Slow8) != 1 || doc.Slow8[0].Route != "/api/share" || doc.Slow8[0].DurationMS != 9000 {
		t.Fatalf("slow8 wrong: %+v", doc.Slow8)
	}
	if doc.Slow8[0].ClientIP != "10.0.0.1" || doc.Slow8[0].RID != "r3" {
		t.Fatalf("slow8 row fields wrong: %+v", doc.Slow8[0])
	}
}

func TestAccessSummaryWSAndDiagExport(t *testing.T) {
	a := newSummaryAnalyzer(t)
	base := time.Date(2026, 12, 22, 14, 0, 0, 0, time.Local)
	wsRoute := "/api/terminals/:id/ws"
	// WS 三连：10s（短）、70s（长）、5s（短）
	for _, d := range []time.Duration{10 * time.Second, 70 * time.Second, 5 * time.Second} {
		a.observeAccessRequest(slowRequest{
			completedAt: base, duration: d, status: 101, method: "GET", route: wsRoute,
		})
		a.ginLines++
	}
	// 诊断导出摩擦：409 + 429 + 一条 200 慢导出（最长耗时）
	a.observeAccessRequest(slowRequest{completedAt: base, duration: 40 * time.Second, status: 409, method: "GET", route: diagExportRoute})
	a.observeAccessRequest(slowRequest{completedAt: base, duration: 2 * time.Second, status: 429, method: "GET", route: diagExportRoute})
	a.observeAccessRequest(slowRequest{completedAt: base, duration: 45 * time.Second, status: 200, method: "GET", route: diagExportRoute})
	a.ginLines += 3

	doc := a.buildAccessSummary(base.Add(time.Hour))
	if doc.WS.Connections != 3 || doc.WS.ShortLived != 2 {
		t.Fatalf("ws counters wrong: %+v", doc.WS)
	}
	if doc.WS.ShortRatio < 0.66 || doc.WS.ShortRatio > 0.67 {
		t.Fatalf("short ratio = %f", doc.WS.ShortRatio)
	}
	if doc.DiagExport.Conflict409 != 1 || doc.DiagExport.RateLimited429 != 1 || doc.DiagExport.MaxDurationMS != 45000 {
		t.Fatalf("diagExport wrong: %+v", doc.DiagExport)
	}
	// WS 行不进路由分位样本（时长=连接生命周期）
	var wsRow *accessRouteSummary
	for i := range doc.Routes {
		if doc.Routes[i].Route == wsRoute {
			wsRow = &doc.Routes[i]
		}
	}
	if wsRow == nil || wsRow.WSCount != 3 || wsRow.SampleCount != 0 || wsRow.Count != 0 {
		t.Fatalf("ws route row must count only (no duration samples): %+v", wsRow)
	}
}

func TestAccessSummaryReservoirCap(t *testing.T) {
	a := newSummaryAnalyzer(t)
	base := time.Date(2026, 12, 22, 14, 0, 0, 0, time.Local)
	for i := 0; i < accessDistSample*3; i++ {
		a.observeAccessRequest(slowRequest{
			completedAt: base, duration: time.Duration(i%7+1) * time.Millisecond,
			status: 200, method: "GET", route: "/api/hot",
		})
		a.ginLines++
	}
	doc := a.buildAccessSummary(base)
	if len(doc.Routes) != 1 || doc.Routes[0].SampleCount != accessDistSample {
		t.Fatalf("reservoir must cap at %d, got %+v", accessDistSample, doc.Routes)
	}
	if doc.Routes[0].Count != int64(accessDistSample*3) {
		t.Fatalf("count must stay exact: %+v", doc.Routes[0])
	}
}

// 路由键满：冷门路由被挤掉且计数浮出，热路由分位数不受影响
func TestAccessSummaryRouteKeyCap(t *testing.T) {
	a := newSummaryAnalyzer(t)
	base := time.Date(2026, 12, 22, 14, 0, 0, 0, time.Local)
	for i := 0; i < accessMaxRoutes+10; i++ {
		a.observeAccessRequest(slowRequest{
			completedAt: base, duration: 3 * time.Millisecond, status: 200,
			method: "GET", route: "/api/route-" + itoa(i),
		})
		a.ginLines++
	}
	doc := a.buildAccessSummary(base)
	if len(doc.Routes) != accessMaxRoutes || doc.RoutesDropped != 10 {
		t.Fatalf("routes = %d dropped = %d, want %d/10", len(doc.Routes), doc.RoutesDropped, accessMaxRoutes)
	}
}

// 窗口内没有任何 [GIN] 行：status=skipped（不装 0——可能没日志也可能格式漂移）
func TestAccessSummarySkippedWithoutGinLines(t *testing.T) {
	a := newSummaryAnalyzer(t)
	doc := a.buildAccessSummary(time.Now())
	if doc.Status != "skipped" || doc.Reason == "" {
		t.Fatalf("empty window must be skipped with reason: %+v", doc)
	}
}

// 渲染面：JSON 可解析且 routes/freeze/ws 三键在场
func TestAccessSummaryRenderJSON(t *testing.T) {
	a := newSummaryAnalyzer(t)
	a.ginLines = 5
	a.observeAccessRequest(slowRequest{
		completedAt: time.Now(), duration: 3 * time.Millisecond, status: 200,
		method: "GET", route: "/api/x",
	})
	text := renderAccessSummaryJSON(a, time.Now())
	var doc accessSummaryDoc
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		t.Fatalf("render not valid JSON: %v", err)
	}
	if !strings.Contains(text, `"routes"`) || !strings.Contains(text, `"ws"`) {
		t.Fatalf("render missing sections:\n%s", text)
	}
}
