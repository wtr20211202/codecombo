package diagnostics

import (
	"strings"
	"testing"
	"time"
)

// 进程归因测试（P-20261223-8 S3）：榜序/截断/解析纯函数 + step 三态（shallow
// skipped / CLI skipped / deep 实跑）。deep 实跑在 linux 上压缩采样窗（真枚举
// 本测试进程的 cgroup——零特权只读面）；非 linux 平台如实 skipped 契约另钉。

func TestProcessTopBoardSortingAndCap(t *testing.T) {
	rows := make([]ProcessTopRow, 0, processTopRows+3)
	// IO 榜：pid3(900) > pid1(500+200=700) > pid2(100)；RSS 榜：pid2 > pid1 > pid3
	for i := int64(1); i <= processTopRows+2; i++ {
		rows = append(rows, ProcessTopRow{PID: i, Comm: "p", RSSMB: float64(processTopRows + 2 - i)})
	}
	rows[0].IOReadBytesDelta, rows[0].IOWriteBytesDelta = 500, 200
	rows[1].IOReadBytesDelta = 100
	rows[2].IOReadBytesDelta = 900
	rows[0].CPUPercent, rows[1].CPUPercent = 12.5, 300

	io := processTopBoard(rows, lessByIO)
	if len(io) != processTopRows {
		t.Fatalf("io board cap = %d, want %d", len(io), processTopRows)
	}
	if io[0].PID != 3 || io[1].PID != 1 || io[2].PID != 2 {
		t.Fatalf("io board order wrong: %v", []int64{io[0].PID, io[1].PID, io[2].PID})
	}
	cpu := processTopBoard(rows, lessByCPU)
	if cpu[0].PID != 2 || cpu[1].PID != 1 {
		t.Fatalf("cpu board order wrong: %v", []int64{cpu[0].PID, cpu[1].PID})
	}
	rss := processTopBoard(rows, lessByRSS)
	if rss[0].PID != 1 { // RSS = 17-i 递减：pid1 最高
		t.Fatalf("rss board order wrong: first=%d", rss[0].PID)
	}
}

func TestParsePidListBoundsAndParses(t *testing.T) {
	got, trunc := parsePidList("12\n34\n 56 \nnotapid\n0\n")
	if trunc || len(got) != 3 || got[0] != 12 || got[2] != 56 {
		t.Fatalf("parse = %v trunc=%v", got, trunc)
	}
	big := strings.Repeat("7\n", processTopMaxProcs+50)
	got, trunc = parsePidList(big)
	if !trunc || len(got) != processTopMaxProcs {
		t.Fatalf("cap = %d trunc=%v, want %d true", len(got), trunc, processTopMaxProcs)
	}
}

func TestParseProcIOBytes(t *testing.T) {
	text := "rchar: 100\nwchar: 200\nread_bytes: 4096\nwrite_bytes: 8192\ncancelled_write_bytes: 0\n"
	r, w := parseProcIOBytes(text)
	if r != 4096 || w != 8192 {
		t.Fatalf("parse = %d/%d, want 4096/8192", r, w)
	}
}

// shallow 档：条目在场、内容 skipped（absent 即证据——读者不猜「没采」还是「0」）
func TestProcessTopStepShallowSkipped(t *testing.T) {
	dir, now := fixtureDir(t)
	env := newTestStepEnv(t, dir, now)

	processTopStep{}.run(env)

	if !strings.Contains(env.board.processTopJSON, `"status": "skipped"`) {
		t.Fatalf("shallow form must be skipped: %q", env.board.processTopJSON)
	}
	if !strings.Contains(env.board.processTopJSON, "deep-only") {
		t.Fatalf("skip reason must say deep-only: %q", env.board.processTopJSON)
	}
	got := probeIDs(env.report)
	if len(got) != 1 || got[0] != "proc:process-top" || env.report.Probes()[0].Status != string(ProbeSkipped) {
		t.Fatalf("shallow must register a skipped ledger entry, ledger = %+v", env.report.Probes())
	}
}

// CLI 形态（deep 开）：归因的是采集器自身进程——如实 skipped 不装作服务
func TestProcessTopStepCLISkipped(t *testing.T) {
	dir, now := fixtureDir(t)
	env := newTestStepEnv(t, dir, now)
	env.opts.Deep = true
	env.opts.Source = "cli"

	processTopStep{}.run(env)

	if !strings.Contains(env.board.processTopJSON, `"status": "skipped"`) ||
		!strings.Contains(env.board.processTopJSON, "COLLECTOR") {
		t.Fatalf("CLI form must be skipped with collector-process reason: %q", env.board.processTopJSON)
	}
}

// deep + api 形态：实跑（linux 真枚举本测试进程 cgroup；非 linux 平台返回
// skipped 文档——两形态都不报错、榜单/缺席缘由如实）
func TestProcessTopStepDeepRuns(t *testing.T) {
	dir, now := fixtureDir(t)
	env := newTestStepEnv(t, dir, now)
	env.opts.Deep = true
	prevWindow := processTopWindow
	processTopWindow = time.Millisecond
	defer func() { processTopWindow = prevWindow }()

	processTopStep{}.run(env)

	if env.board.processTopJSON == "" {
		t.Fatal("deep form must produce process-top content")
	}
	got := probeIDs(env.report)
	if len(got) != 1 || got[0] != "proc:process-top" || env.report.Probes()[0].Deep != true {
		t.Fatalf("ledger = %v, want single deep proc:process-top", got)
	}
	// 非 linux 平台整段 skipped（含缘由）；linux 平台 status=ok 且自带枚举源注记
	if strings.Contains(env.board.processTopJSON, `"status": "skipped"`) {
		if !strings.Contains(env.board.processTopJSON, "/proc") {
			t.Fatalf("non-linux skip reason must name the /proc dependency: %q", env.board.processTopJSON)
		}
		return
	}
	if !strings.Contains(env.board.processTopJSON, `"status": "ok"`) {
		t.Fatalf("deep linux form must be ok: %q", env.board.processTopJSON)
	}
}
