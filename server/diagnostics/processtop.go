package diagnostics

import (
	"encoding/json"
	"sort"
	"strconv"
	"strings"
	"time"
)

// 进程归因（P-20261223-8 S3）：「谁在读写盘 / 谁在吃 CPU」。此前只有全机累计
// 计数与自身进程 IO（procinfo/procinfo_linux.go），进程树只留提及本进程的行
// ——12-22 排障时「是会话里的进程在写盘」是拿 systemd 的 TasksCurrent 减去
// 后端自身**推断**出来的；本采集面把推断变成导出即得。
//
// 形态（deep 档专属）：枚举本进程 cgroup 内进程（v2 读 cgroup.procs；v1 无
// 统一枚举面，退化为沿自身 pid 的子孙进程树并注记），间隔约 2 秒两次采
// /proc/<pid>/io 与 /proc/<pid>/stat，出三张 Top-15 榜（IO 字节增量 / CPU% /
// RSS 绝对值）写 state/process-top.json。
//
// 隐私红线：只取可执行名 comm（/proc/<pid>/comm，内核 TASK_COMM_LEN 16 字节），
// **绝不取命令行参数**（cmdline 里可能有 token/口令）。yama ptrace_scope=1 下
// 同 uid 非子孙进程读 /proc/<pid>/io 会 EACCES——读不到跳过并计数，不提权。
// tmux pane 根进程能对上的标出所属终端会话名（socket 名与 server/terminal/
// tmux_cmd.go 的 tmuxSocketName 同字面量——叶子包不 import terminal，注释互指）。

const (
	// processTopRows 三张榜各自行数
	processTopRows = 15
	// processTopMaxProcs 枚举进程数上限（cgroup 极端场景有界；超出如实计数）
	processTopMaxProcs = 256
	// processTopCommMax comm 展示截断（防异常长 comm）
	processTopCommMax = 64
	// processTopSessionHops 向上找 tmux pane 根进程的最大代数
	processTopSessionHops = 8
)

// processTopWindow 两窗采样间隔（var 仅为测试压缩——deep 档专属、每包一次）
var processTopWindow = 2 * time.Second

// ProcessTopRow 榜单单行（comm 只取可执行名；session=tmux 终端会话名，可对上时）
type ProcessTopRow struct {
	PID     int64  `json:"pid"`
	Comm    string `json:"comm"`
	Session string `json:"session,omitempty"`
	// IOReadBytesDelta / IOWriteBytesDelta 两窗间 /proc/<pid>/io 的
	// read_bytes/write_bytes 增量（物理 IO，含 page cache 回写语义见内核文档）
	IOReadBytesDelta  int64 `json:"ioReadBytesDelta,omitempty"`
	IOWriteBytesDelta int64 `json:"ioWriteBytesDelta,omitempty"`
	// CPUPercent 两窗间 (utime+stime) 增量折算（单核归一，可 >100；CLK_TCK 按
	// 100 计——Linux 用户态 ABI 恒值，见 doc.Note）
	CPUPercent float64 `json:"cpuPercent,omitempty"`
	// RSSMB 第二窗时刻的常驻内存（绝对值，非增量）
	RSSMB float64 `json:"rssMb,omitempty"`
}

// processTopDoc state/process-top.json 顶层结构
type processTopDoc struct {
	GeneratedAt string `json:"generatedAt"`
	Status      string `json:"status"` // ok | skipped
	Reason      string `json:"reason,omitempty"`
	// Source 枚举来源：cgroup-v2 | descendants（cgroup v1 退化为自身子孙树）|
	// self（枚举失败只剩自身）
	Source string `json:"source,omitempty"`
	// CgroupVersion 2|1|0（0=未知）
	CgroupVersion int `json:"cgroupVersion,omitempty"`
	// WindowMS 两窗间隔
	WindowMS int64 `json:"windowMs,omitempty"`
	// Enumerated 枚举到的进程数（截断前）；Sampled 两窗都采到的进程数；
	// Denied /proc/<pid>/io 读不到计数（yama ptrace_scope=1 的同 uid 非子孙）
	Enumerated int `json:"enumerated,omitempty"`
	Sampled    int `json:"sampled,omitempty"`
	Denied     int `json:"denied,omitempty"`
	// Truncated 枚举数超上限（前 processTopMaxProcs 个；cgroup.procs 无排序语义）
	Truncated bool `json:"truncated,omitempty"`
	// TmuxPaneMap 是否拿到了 tmux pane→会话名映射（拿不到时 Session 全空）
	TmuxPaneMap bool            `json:"tmuxPaneMap,omitempty"`
	TopIO       []ProcessTopRow `json:"topIo,omitempty"`
	TopCPU      []ProcessTopRow `json:"topCpu,omitempty"`
	TopRSS      []ProcessTopRow `json:"topRss,omitempty"`
	Note        string          `json:"note"`
}

// skippedProcessTopJSON skipped 占位（非 deep / CLI 形态——absent 即证据纪律）
func skippedProcessTopJSON(reason string) string {
	doc := processTopDoc{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Status:      "skipped",
		Reason:      reason,
		Note: "process attribution needs a ~2s two-sample window and is deep-mode only; " +
			"only executable names (comm) are collected — command lines are never read",
	}
	buf, _ := json.MarshalIndent(doc, "", "  ")
	return string(buf) + "\n"
}

// processTopBoard 板榜截取（降序前 processTopRows 行；并列按 pid 升序稳定次序）
func processTopBoard(rows []ProcessTopRow, less func(a, b ProcessTopRow) bool) []ProcessTopRow {
	sorted := append([]ProcessTopRow(nil), rows...)
	sort.SliceStable(sorted, func(i, j int) bool {
		if less(sorted[i], sorted[j]) {
			return true
		}
		if less(sorted[j], sorted[i]) {
			return false
		}
		return sorted[i].PID < sorted[j].PID
	})
	if len(sorted) > processTopRows {
		sorted = sorted[:processTopRows]
	}
	return sorted
}

// renderProcessTopJSON state/process-top.json 渲染
func renderProcessTopJSON(doc processTopDoc) string {
	buf, err := json.MarshalIndent(doc, "", "  ")
	if err != nil {
		return "{}\n"
	}
	return string(buf) + "\n"
}

// processTopStep 编排单元（deep 档专属；shallow/CLI 写 skipped 占位——self-probe
// 同款「条目恒在场、结局如实」语义）
type processTopStep struct{}

func (processTopStep) id() string       { return "process-top" }
func (processTopStep) kind() string     { return "proc" }
func (processTopStep) phase() stepPhase { return phaseMain }

func (processTopStep) run(env *stepEnv) {
	switch {
	case !env.opts.Deep:
		env.board.processTopJSON = skippedProcessTopJSON(
			"process attribution is deep-only (?deep=1 / --deep): it spends a ~2s two-sample window inside the budget")
		// 账本条目恒在场（缺席即证据——读者分得清「没采」和「这档不采」）
		env.report.Add(ProbeResult{
			ID: "proc:process-top", Kind: "proc", Status: string(ProbeSkipped), Deep: false,
			Note: "deep-only step — enable ?deep=1 to attribute cgroup IO/CPU/RSS top processes",
		})
		return
	case env.opts.Source == "cli":
		env.board.processTopJSON = skippedProcessTopJSON(
			"offline CLI collection would attribute the COLLECTOR process, not the diagnosed service")
		env.report.Add(ProbeResult{
			ID: "proc:process-top", Kind: "proc", Status: string(ProbeSkipped), Deep: true,
			Note: "CLI form would describe the collector process",
		})
		return
	}
	var doc processTopDoc
	env.report.Timed("proc:process-top", "proc", true, 0, func() (int64, string, ProbeStatus) {
		doc = collectProcessTop()
		note := "comm only, no command lines; io reads denied by yama are counted in denied"
		if doc.Denied > 0 {
			note += " (denied=" + itoa(doc.Denied) + ")"
		}
		return 0, note, ProbeOK
	})
	env.board.processTopJSON = renderProcessTopJSON(doc)
}

// topBoardLess 三张榜排序键（IO 按读+写字节增量合计；CPU 按百分比；RSS 绝对值）
func lessByIO(a, b ProcessTopRow) bool {
	return a.IOReadBytesDelta+a.IOWriteBytesDelta > b.IOReadBytesDelta+b.IOWriteBytesDelta
}

func lessByCPU(a, b ProcessTopRow) bool { return a.CPUPercent > b.CPUPercent }

func lessByRSS(a, b ProcessTopRow) bool { return a.RSSMB > b.RSSMB }

// parsePidList cgroup.procs 文本 → pid 清单（有界截断，cgroup.procs 无排序语义）。
// 纯函数落平台中立文件——单测三平台可跑
func parsePidList(text string) ([]int64, bool) {
	fields := strings.Fields(text)
	truncated := len(fields) > processTopMaxProcs
	out := make([]int64, 0, len(fields))
	for _, f := range fields {
		n, err := strconv.ParseInt(f, 10, 64)
		if err != nil || n <= 0 {
			continue
		}
		out = append(out, n)
		if len(out) >= processTopMaxProcs {
			break
		}
	}
	return out, truncated
}

// parseProcIOBytes /proc/<pid>/io 的 read_bytes / write_bytes（linux 实读，
// 解析纯函数平台中立——单测可跑）
func parseProcIOBytes(text string) (read, write int64) {
	for _, line := range strings.Split(text, "\n") {
		k, v, ok := strings.Cut(line, ":")
		if !ok {
			continue
		}
		n, _ := strconv.ParseInt(strings.TrimSpace(v), 10, 64)
		switch k {
		case "read_bytes":
			read = n
		case "write_bytes":
			write = n
		}
	}
	return read, write
}
