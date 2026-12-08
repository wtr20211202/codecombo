package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// route 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestRouteAggKeySentinels(t *testing.T) {
	cases := []struct{ route, raw, want string }{
		{"/api/projects/:id/files", "/api/projects/abc/files", "/api/projects/:id/files"}, // 匹配路由原样
		{"unmatched", "/api/unknown-thing", "*api-other*"},                                // api 前缀轨
		{"unmatched", "/robots.txt", "*static*"},                                          // 静态轨
		{"unmatched", "/api", "*api-other*"},
		{"", "/s/sc_secrettoken123", "*static*"}, // 未匹配不写原始路径
	}
	for _, c := range cases {
		if got := routeAggKey(c.route, c.raw); got != c.want {
			t.Fatalf("routeAggKey(%q,%q)=%q want %q", c.route, c.raw, got, c.want)
		}
	}
}

func TestRoutesAggregationOrderWSExpiry(t *testing.T) {
	ResetRoutesForTesting()
	t.Cleanup(ResetRoutesForTesting)
	ResetTimelineForTesting()
	t.Cleanup(ResetTimelineForTesting)
	// WS：只计次，不进 totalMs/maxMs
	RecordRouteSample("/ws/terminal/:id", "/ws/terminal/1", 200, 500000, true)
	RecordRouteSample("/api/slow", "/api/slow", 200, 1200, false)
	RecordRouteSample("/api/slow", "/api/slow", 200, 300, false)
	RecordRouteSample("/api/slow", "/api/slow", 404, 10, false)
	RecordRouteSample("/api/slow", "/api/slow", 500, 20, false)
	RecordRouteSample("/api/fast", "/api/fast", 200, 50, false)
	doc := RoutesSnapshot(time.Now(), "api")
	if doc.Status != "ok" {
		t.Fatalf("status=%q", doc.Status)
	}
	if len(doc.Rows) != 3 {
		t.Fatalf("rows=%d want 3", len(doc.Rows))
	}
	byRoute := map[string]routeRow{}
	for _, r := range doc.Rows {
		byRoute[r.Route] = r
	}
	ws := byRoute["/ws/terminal/:id"]
	if ws.Count != 1 || ws.WSCount != 1 || ws.TotalMS != 0 || ws.MaxMS != 0 {
		t.Fatalf("WS must count but not accrue duration: %+v", ws)
	}
	slow := byRoute["/api/slow"]
	// TotalMS 含 4xx/5xx 的耗时（只有 WS 不计）：1200+300+10+20=1530；Avg=1530/4
	if slow.Count != 4 || slow.Count4xx != 1 || slow.Count5xx != 1 || slow.TotalMS != 1530 || slow.MaxMS != 1200 || slow.AvgMS != 382 {
		t.Fatalf("slow aggregation wrong: %+v", slow)
	}
	// 热点榜：totalMs 降序
	if doc.Rows[0].Route != "/api/slow" {
		t.Fatalf("hotspot order wrong: first=%s", doc.Rows[0].Route)
	}
	// 快/WS 排后（totalMs=0 并列 → 字典序）
	if doc.Rows[1].Route != "/api/fast" || doc.Rows[2].Route != "/ws/terminal/:id" {
		t.Fatalf("tie order wrong: %v %v", doc.Rows[1].Route, doc.Rows[2].Route)
	}
}

func TestRoutesHourBucketExpiry(t *testing.T) {
	ResetRoutesForTesting()
	t.Cleanup(ResetRoutesForTesting)
	// 25 小时前写入（直接操纵环——绕过 RecordRouteSample 的 time.Now）
	oldHour := routeHourOf(time.Now()) - 25
	routesState.mu.Lock()
	routesState.routes["/api/old"] = map[int64]*routeHourBucket{
		oldHour: {count: 9, totalMs: 900, maxMs: 900},
	}
	routesState.mu.Unlock()
	doc := RoutesSnapshot(time.Now(), "api")
	for _, r := range doc.Rows {
		if r.Route == "/api/old" {
			t.Fatal("expired hour bucket must be dropped at read time")
		}
	}
	if len(doc.Rows) != 0 {
		t.Fatalf("only the expired bucket existed, rows=%d", len(doc.Rows))
	}
}

func TestRoutesSentinelAndPrivacy(t *testing.T) {
	ResetRoutesForTesting()
	t.Cleanup(ResetRoutesForTesting)
	// 未匹配 API 面与静态面分轨；raw path 带 token 不入任何键
	RecordRouteSample("unmatched", "/api/secret-admin-panel?token=abc", 404, 5, false)
	RecordRouteSample("unmatched", "/s/sc_leaketoken123456", 200, 3, false)
	doc := RoutesSnapshot(time.Now(), "api")
	byRoute := map[string]routeRow{}
	for _, r := range doc.Rows {
		byRoute[r.Route] = r
		if r.Sentinel && strings.Contains(r.Route, "token") {
			t.Fatalf("raw path leaked into a sentinel key: %s", r.Route)
		}
	}
	if r := byRoute["*api-other*"]; r.Count != 1 {
		t.Fatalf("*api-other* track missing: %+v", byRoute)
	}
	if r := byRoute["*static*"]; r.Count != 1 {
		t.Fatalf("*static* track missing: %+v", byRoute)
	}
	out := renderRoutesJSON(time.Now(), "api")
	if strings.Contains(out, "leaketoken") || strings.Contains(out, "secret-admin") {
		t.Fatal("routes.json must never carry raw paths")
	}
	// CLI 形态：如实 skipped
	cliDoc := RoutesSnapshot(time.Now(), "cli")
	if cliDoc.Status != "skipped" || cliDoc.Reason == "" {
		t.Fatalf("cli routes must be skipped with reason: %+v", cliDoc)
	}
}

func TestRoutesEvictionKeepsHotspots(t *testing.T) {
	ResetRoutesForTesting()
	t.Cleanup(ResetRoutesForTesting)
	// 填满 + 溢出：totalMs 最小的路由被淘汰，热点保留
	for i := 0; i < routesMaxRoutes; i++ {
		route := "/api/route-" + strings.Repeat("x", i+1) + "-" + itoa(i)
		RecordRouteSample(route, route, 200, int64(1000+i), false)
	}
	RecordRouteSample("/api/hot", "/api/hot", 200, 999999, false) // 热点挤入（淘汰 totalMs=1000 最冷者）
	RecordRouteSample("/api/cold", "/api/cold", 200, 1, false)    // 再挤入（淘汰次冷者）
	doc := RoutesSnapshot(time.Now(), "api")
	if doc.Count > routesMaxRoutes {
		t.Fatalf("route cap broken: %d", doc.Count)
	}
	found := map[string]bool{}
	for _, r := range doc.Rows {
		found[r.Route] = true
	}
	if !found["/api/hot"] || !found["/api/cold"] {
		t.Fatalf("new arrivals must survive eviction (they evict older, colder keys): hot=%v cold=%v", found["/api/hot"], found["/api/cold"])
	}
	if doc.Dropped < 2 {
		t.Fatalf("eviction must be observable (dropped counter), got %d", doc.Dropped)
	}
}
