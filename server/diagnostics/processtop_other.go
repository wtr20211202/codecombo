//go:build !linux

package diagnostics

import "time"

// 非 Linux 进程归因：数据源是 /proc/<pid>/{io,stat,comm}——Windows/macOS 没有
// 同口径零特权读取面（platform 深采里 Windows 刻意不做进程树：扫描贵、值低，
// `tasklist /FI "PID eq <pid>"` 的指引在包内 README）。本步在非 Linux 深度档
// 如实 skipped，不硬造近似值（host.json process 段「不跨平台等值换算」先例）。
func collectProcessTop() processTopDoc {
	return processTopDoc{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Status:      "skipped",
		Reason: "process attribution reads /proc/<pid>/{io,stat,comm} — Linux only; " +
			"use `tasklist /FI \"PID eq <pid>\"` (Windows, pid from state/runtime.json) or " +
			"`ps` (macOS) on the host, and host.json process for this process's own CPU/RSS",
		Note: "only executable names (comm) would be collected — command lines are never read",
	}
}
