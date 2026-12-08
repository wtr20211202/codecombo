package diagnostics

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// loganalysi 单元测试（P-20261127-2 按编排单元重组：轮次命名文件退役，
// 函数体零改动搬运；单测仍走白盒，不加公共 API）

func TestParseGinLineQuotedSlog(t *testing.T) {
	line := `time=2026-11-24T21:37:01Z level=INFO msg="[GIN] 2026/11/24 - 21:37:01 | 200 |   2m33s |    192.168.1.5 | GET      \"/api/share?token=SECRET\" rid=abc123def456"`
	a := newAnalyzer(NewRedactor(t.TempDir(), true))
	sr, ok := a.parseGinLine(line, "logs/x.log")
	if !ok {
		t.Fatal("quoted slog gin line must parse")
	}
	if sr.duration != 2*time.Minute+33*time.Second {
		t.Fatalf("duration = %v", sr.duration)
	}
	if sr.rid != "abc123def456" {
		t.Fatalf("rid = %q", sr.rid)
	}
	if sr.clientIP != "192.168.1.5" {
		t.Fatalf("clientIp = %q", sr.clientIP)
	}
	if strings.Contains(sr.route, "token") || strings.Contains(sr.route, "?") {
		t.Fatalf("query must be dropped from route, got %q", sr.route)
	}
	if sr.route != "/api/share" {
		t.Fatalf("route = %q", sr.route)
	}
	if !sr.startedAt.Equal(sr.completedAt.Add(-sr.duration)) {
		t.Fatal("startedAt must be completedAt - latency")
	}
	// 非 GIN 行不解析
	if _, ok := a.parseGinLine("plain log line", "logs/x.log"); ok {
		t.Fatal("non-GIN line must not parse")
	}
}

func TestTemplateRoute(t *testing.T) {
	cases := map[string]string{
		"/api/projects/550e8400-e29b-41d4-a716-446655440000/files": "/api/projects/:id/files",
		"/api/terminal/12345":                    "/api/terminal/:id",
		"/api/x/0123456789abcdef":                "/api/x/:id",
		"/api/share/sc_abcdefghijklmnopqrstuvwx": "/api/share/:id",
		"/api/health":                            "/api/health",
	}
	for in, want := range cases {
		if got := templateRoute(in); got != want {
			t.Fatalf("templateRoute(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestErrorSignatureDedupe(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "codecombo-2026-11-24.log")
	body := strings.Join([]string{
		`time=2026-11-24T09:00:01Z level=ERROR msg="tls: unknown certificate from 10.0.0.5 attempt 1"`,
		`time=2026-11-24T09:00:02Z level=ERROR msg="tls: unknown certificate from 10.0.0.5 attempt 2"`,
		`time=2026-11-24T09:00:03Z level=ERROR msg="tls: unknown certificate from 10.0.0.5 attempt 3"`,
	}, "\n") + "\n"
	if err := os.WriteFile(path, []byte(body), 0o644); err != nil {
		t.Fatal(err)
	}
	an := newAnalyzer(NewRedactor(dir, true))
	st := an.analyze("logs/x.log", path, int64(len(body)))
	if st.errors != 3 {
		t.Fatalf("errors = %d", st.errors)
	}
	out := renderErrors(an)
	// 同一签名只写一次原文，签名表给 count=3（TLS 风暴收敛）
	if n := strings.Count(out, "unknown certificate"); n > 3 {
		t.Fatalf("signature dedupe failed, occurrences=%d\n%s", n, out)
	}
	if !strings.Contains(out, "3 | ") {
		t.Fatalf("signature table missing count=3:\n%s", out)
	}
}

func TestSlowRequestsRenderingDropsQuery(t *testing.T) {
	a := newAnalyzer(NewRedactor(t.TempDir(), true))
	a.slow = []slowRequest{{
		file: "logs/x.log", completedAt: time.Date(2026, 11, 24, 21, 37, 1, 0, time.Local),
		startedAt: time.Date(2026, 11, 24, 21, 34, 28, 0, time.Local),
		duration:  2*time.Minute + 33*time.Second, status: 200, method: "GET",
		route: "/api/share", rid: "abc", clientIP: "10.0.0.5",
	}}
	out := a.renderSlowRequests()
	if !strings.Contains(out, "/api/share") || strings.Contains(out, "token=") {
		t.Fatalf("slow-requests output wrong:\n%s", out)
	}
	if !strings.Contains(out, "153000") {
		t.Fatalf("durationMs missing:\n%s", out)
	}
}

// 连续 gap 合并：多文件时间轴交叉/窗口切段会为同一段静默各报一次，
// 合并后只留一条（start 取最早、end 取最晚、上下文取后段）

// 连续 gap 合并：多文件时间轴交叉/窗口切段会为同一段静默各报一次，
// 合并后只留一条（start 取最早、end 取最晚、上下文取后段）
func TestMergeGaps(t *testing.T) {
	t0 := time.Date(2026, 11, 24, 21, 34, 0, 0, time.Local)
	gaps := []gapCandidate{
		{start: t0.Add(10 * time.Minute), end: t0.Add(12 * time.Minute), after: []string{"b"}},
		{start: t0, end: t0.Add(3 * time.Minute), before: []string{"a"}},
		{start: t0.Add(3 * time.Minute), end: t0.Add(10 * time.Minute)},
	}
	out := mergeGaps(gaps)
	if len(out) != 1 {
		t.Fatalf("merged gaps = %d, want 1: %+v", len(out), out)
	}
	if !out[0].start.Equal(t0) || !out[0].end.Equal(t0.Add(12*time.Minute)) {
		t.Fatalf("merged range = %s..%s", out[0].start, out[0].end)
	}
	if len(out[0].before) != 1 || len(out[0].after) != 1 {
		t.Fatalf("context must keep first-before and last-after: %+v", out[0])
	}
}

// 窗口边界的伪 gap：头窗口末尾与尾窗口开头之间隔着被省略的中段，不能算停顿

// 窗口边界的伪 gap：头窗口末尾与尾窗口开头之间隔着被省略的中段，不能算停顿
func TestWindowedAnalysisDoesNotInventSeamGap(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "big.log")
	var b strings.Builder
	line := func(ts string) string {
		return `time=` + ts + ` level=INFO msg="[GIN] ` + ts[:10] + ` - ` + ts[11:19] + ` | 200 | 5ms | 10.0.0.5 | GET \"/api/x\" rid=r1"` + "\n"
	}
	b.WriteString(line("2026-11-24T09:00:00Z"))
	// 20MiB：超过 head(2MiB)+tail(14MiB) 才真正进入窗口形态（8–16MiB 区间
	// head+tail 已覆盖全文，装箱层按全带处理）
	b.WriteString(strings.Repeat("# filler\n", (20<<20)/9))
	b.WriteString(line("2026-11-24T23:00:00Z"))
	if err := os.WriteFile(path, []byte(b.String()), 0o644); err != nil {
		t.Fatal(err)
	}
	a := newAnalyzer(NewRedactor(dir, true))
	st := a.analyze("logs/big.log", path, int64(b.Len()))
	if !st.windowed {
		t.Fatal("file must be analysed as a window")
	}
	if len(a.gaps) != 0 {
		t.Fatalf("seam must not produce a gap, got %d", len(a.gaps))
	}
}

// 采集报告契约：Plan 产出的 manifest 带 deep 字段（增量契约），
// collection-report 记录探针五态且带 logWrite 段
