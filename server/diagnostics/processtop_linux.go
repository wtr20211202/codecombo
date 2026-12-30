//go:build linux

package diagnostics

import (
	"context"
	"os"
	"os/exec"
	"sort"
	"strconv"
	"strings"
	"time"
)

// Linux 进程归因（P-20261223-8 S3）：cgroup v2 枚举 + 两窗 /proc 采样 +
// tmux pane 会话名对账。零特权：EACCES 如实计数不提权；cmdline 永不读取。

// tmuxPaneSockets 尝试的 tmux socket 清单（首个成功的映射生效）。codecombo 是
// 产品 socket（server/terminal/tmux_cmd.go tmuxSocketName 同字面量——叶子包不
// import terminal，改名时两处同改）；legacy 是 P-20261025-1 前的旧名；"" 是
// 用户默认 socket（外部会话面，terminal/tmux_external_unix.go 同口径）。
var tmuxPaneSockets = []string{"codecombo", "simple-coding", ""}

// procSample 单进程单窗采样
type procSample struct {
	pid      int64
	ppid     int64
	comm     string
	ioRead   int64
	ioWrite  int64
	ioOK     bool
	cpuTicks int64 // utime+stime
	rssPages int64
}

// collectProcessTop 两窗采样出三张榜
func collectProcessTop() processTopDoc {
	doc := processTopDoc{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Status:      "ok",
		Note: "process attribution inside this process's cgroup (v2: cgroup.procs; v1 fallback: own " +
			"descendant tree, noted). Two samples ~2s apart of /proc/<pid>/io and /proc/<pid>/stat; " +
			"cpuPercent assumes CLK_TCK=100 (the universal Linux userspace ABI) and is single-core " +
			"normalized (can exceed 100%). Only executable names (comm) are collected — command lines " +
			"are NEVER read; io reads denied (yama ptrace_scope=1 for non-descendants) are counted in denied, not retried",
	}

	pids, source, cgVer, truncated := enumerateCgroupPids()
	doc.Source = source
	doc.CgroupVersion = cgVer
	doc.Enumerated = len(pids)
	doc.Truncated = truncated
	if len(pids) == 0 {
		doc.Source = "self"
		pids = []int64{int64(os.Getpid())}
		doc.Enumerated = 1
	}

	panes := tmuxPanePidSessionMap()
	doc.TmuxPaneMap = len(panes) > 0

	first := sampleProcBatch(pids, &doc)
	time.Sleep(processTopWindow)
	second := sampleProcBatch(pids, &doc)

	windowSec := processTopWindow.Seconds()
	pageSize := int64(os.Getpagesize())
	rows := make([]ProcessTopRow, 0, len(first))
	for pid, s0 := range first {
		s1, ok := second[pid]
		if !ok {
			continue // 两窗间退出的进程不进榜（半窗数据会误导）
		}
		doc.Sampled++
		row := ProcessTopRow{
			PID:  pid,
			Comm: truncate(s1.comm, processTopCommMax),
			// RSS 取第二窗绝对值
			RSSMB: float64(s1.rssPages*pageSize) / (1024 * 1024),
		}
		if s0.ioOK && s1.ioOK {
			row.IOReadBytesDelta = maxi64(0, s1.ioRead-s0.ioRead)
			row.IOWriteBytesDelta = maxi64(0, s1.ioWrite-s0.ioWrite)
		}
		if windowSec > 0 {
			row.CPUPercent = float64(s1.cpuTicks-s0.cpuTicks) / (100 * windowSec) * 100
			if row.CPUPercent < 0 {
				row.CPUPercent = 0
			}
		}
		row.Session = resolvePaneSession(pid, panes)
		rows = append(rows, row)
	}

	doc.TopIO = processTopBoard(rows, lessByIO)
	doc.TopCPU = processTopBoard(rows, lessByCPU)
	doc.TopRSS = processTopBoard(rows, lessByRSS)
	return doc
}

// enumerateCgroupPids 枚举本进程 cgroup 内的 pid。v2 读 cgroup.procs；v1 无
// 统一枚举面（procinfo readCgroup 同款缺口），退化为沿自身 pid 的子孙进程树
// （/proc 全表 ppid 归并，有界）并注记。
func enumerateCgroupPids() (pids []int64, source string, cgVer int, truncated bool) {
	text, err := readFileBounded("/proc/self/cgroup")
	if err != nil {
		return nil, "self", 0, false
	}
	lines := strings.Split(strings.TrimSpace(text), "\n")
	if len(lines) == 0 {
		return nil, "self", 0, false
	}
	first := strings.SplitN(lines[0], ":", 3)
	if len(first) != 3 {
		return nil, "self", 0, false
	}
	if first[0] == "0" && first[1] == "" && first[2] != "" {
		// v2
		if procs, err := readFileBounded("/sys/fs/cgroup" + first[2] + "/cgroup.procs"); err == nil {
			out, trunc := parsePidList(procs)
			return out, "cgroup-v2", 2, trunc
		}
	}
	// v1（或 v2 procs 读不到）：子孙进程树退化
	out, trunc := descendantPids(int64(os.Getpid()))
	return out, "descendants", 1, trunc
}

// descendantPids 沿自身 pid 的子孙进程树枚举（/proc 全表 ppid 归并；只取
// pid/ppid 两个字段，不读其它内容——遍历的是 stat 首行，有界预算内）
func descendantPids(root int64) ([]int64, bool) {
	entries, err := os.ReadDir("/proc")
	if err != nil {
		return []int64{root}, false
	}
	parent := map[int64]int64{}
	for _, e := range entries {
		pid, err := strconv.ParseInt(e.Name(), 10, 64)
		if err != nil || pid <= 0 {
			continue
		}
		if _, ppid, _, ok := readStatFields(pid); ok {
			parent[pid] = ppid
		}
		if len(parent) >= processTopMaxProcs*4 { // 全表规模防御（树遍历前值）
			break
		}
	}
	out := []int64{}
	queue := []int64{root}
	seen := map[int64]bool{root: true}
	for len(queue) > 0 && len(out) < processTopMaxProcs {
		cur := queue[0]
		queue = queue[1:]
		out = append(out, cur)
		for pid, pp := range parent {
			if pp == cur && !seen[pid] {
				seen[pid] = true
				queue = append(queue, pid)
			}
		}
	}
	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })
	truncated := false
	if len(out) >= processTopMaxProcs && len(queue) > 0 {
		truncated = true
	}
	return out, truncated
}

// sampleProcBatch 一窗采样：/proc/<pid>/io + /proc/<pid>/stat + /proc/<pid>/comm
// （io EACCES 记入 doc.Denied——yama ptrace_scope=1 的同 uid 非子孙进程）
func sampleProcBatch(pids []int64, doc *processTopDoc) map[int64]*procSample {
	out := make(map[int64]*procSample, len(pids))
	for _, pid := range pids {
		s := &procSample{pid: pid}
		if comm, err := readFileBounded("/proc/" + itoa(int(pid)) + "/comm"); err == nil {
			s.comm = strings.TrimSpace(comm)
		}
		if ioText, err := readFileBounded("/proc/" + itoa(int(pid)) + "/io"); err == nil {
			s.ioOK = true
			s.ioRead, s.ioWrite = parseProcIOBytes(ioText)
		} else if os.IsPermission(err) {
			doc.Denied++
		}
		if _, ppid, stat, ok := readStatFields(pid); ok {
			s.ppid = ppid
			s.cpuTicks = stat.utime + stat.stime
			s.rssPages = stat.rssPages
			if s.comm == "" {
				s.comm = stat.comm
			}
		}
		if s.comm == "" && !s.ioOK && s.cpuTicks == 0 {
			continue // 进程两窗间已退出：不占位
		}
		out[pid] = s
	}
	return out
}

// procStat 值段 /proc/<pid>/stat 需要的字段（comm 在括号内，可能含空格/括号
// ——按「第一个 ( 与最后一个 )」之间取，其余按空格切）
type procStatVals struct {
	comm     string
	ppid     int64
	utime    int64
	stime    int64
	rssPages int64
}

// readStatFields 读 /proc/<pid>/stat 的 comm/ppid/utime/stime/rss
// （字段序见 procfs(5)：14 utime / 15 stime / 24 rss pages）
func readStatFields(pid int64) (comm string, ppid int64, vals procStatVals, ok bool) {
	text, err := readFileBounded("/proc/" + itoa(int(pid)) + "/stat")
	if err != nil {
		return "", 0, vals, false
	}
	openIdx := strings.IndexByte(text, '(')
	closeIdx := strings.LastIndexByte(text, ')')
	if openIdx < 0 || closeIdx <= openIdx {
		return "", 0, vals, false
	}
	vals.comm = text[openIdx+1 : closeIdx]
	rest := strings.Fields(text[closeIdx+1:])
	// rest[0]=state(3) rest[1]=ppid(4) … rest[11]=utime(14) rest[12]=stime(15) rest[21]=rss(24)
	if len(rest) > 21 {
		vals.ppid, _ = strconv.ParseInt(rest[1], 10, 64)
		vals.utime, _ = strconv.ParseInt(rest[11], 10, 64)
		vals.stime, _ = strconv.ParseInt(rest[12], 10, 64)
		vals.rssPages, _ = strconv.ParseInt(rest[21], 10, 64)
	} else {
		return "", 0, vals, false
	}
	return vals.comm, vals.ppid, vals, true
}

// tmuxPanePidSessionMap tmux pane 根进程 → 会话名（产品 socket / 旧 socket /
// 默认 socket 三路 best-effort 合并，单路 2s 上限；全部失败返回空表）
func tmuxPanePidSessionMap() map[int64]string {
	out := map[int64]string{}
	for _, sock := range tmuxPaneSockets {
		args := []string{"list-panes", "-a", "-F", "#{pane_pid}\t#{session_name}"}
		if sock != "" {
			args = append([]string{"-L", sock}, args...)
		}
		ctx, cancel := context.WithTimeout(context.Background(), 2*time.Second)
		buf, err := exec.CommandContext(ctx, "tmux", args...).Output()
		cancel()
		if err != nil || len(buf) == 0 {
			continue
		}
		for _, line := range strings.Split(strings.TrimSpace(string(buf)), "\n") {
			pidStr, name, ok := strings.Cut(line, "\t")
			if !ok {
				continue
			}
			pid, err := strconv.ParseInt(strings.TrimSpace(pidStr), 10, 64)
			if err != nil || pid <= 0 {
				continue
			}
			if _, exists := out[pid]; !exists {
				out[pid] = strings.TrimSpace(name)
			}
		}
	}
	return out
}

// resolvePaneSession 该 pid 是否属于某个终端会话（自身是 pane 根，或向上至多
// processTopSessionHops 代命中 pane 根——pane 内跑的命令是 pane 根 shell 的子孙）
func resolvePaneSession(pid int64, panes map[int64]string) string {
	if name, ok := panes[pid]; ok {
		return name
	}
	cur := pid
	for hop := 0; hop < processTopSessionHops; hop++ {
		_, ppid, _, ok := readStatFields(cur)
		if !ok || ppid <= 0 {
			return ""
		}
		if name, ok := panes[ppid]; ok {
			return name
		}
		cur = ppid
	}
	return ""
}
