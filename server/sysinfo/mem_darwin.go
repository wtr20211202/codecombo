//go:build darwin

package sysinfo

import (
	"context"
	"errors"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"time"

	"golang.org/x/sys/unix"
)

// macOS 内存采集（P-20261212-1）：总量走 sysctl hw.memsize（x/sys 现成包装，
// 零子进程）；可用内存无纯 Go 口——vm_stat 的 free+inactive+speculative 是
// 通行近似（不与活动监视器「已用内存」求等值，Note 注明口径来源）。
//
// 子进程纪律（launchd 服务态 PATH 最小化，不依赖服务进程 PATH）：绝对路径
// /usr/bin/vm_stat、/bin/ps；固定 argv 零 shell；2s 超时 + WaitDelay 500ms
// （diagnostics 兜底命令族同款）。
const (
	memCmdTimeout   = 2 * time.Second
	memCmdWaitDelay = 500 * time.Millisecond
)

// MachineMemory 整机内存水位：hw.memsize 总量 + vm_stat 可用页换算。
func MachineMemory() (MachineMem, error) {
	total, err := unix.SysctlUint64("hw.memsize")
	if err != nil {
		return MachineMem{}, err
	}
	pages, pageSize, hasPageSize, err := runVmStat()
	if err != nil {
		return MachineMem{}, err
	}
	note := ""
	if !hasPageSize {
		// 输出缺页大小行（老版本/输出被截）：回落进程自身页大小，不猜数值
		pageSize = uint64(os.Getpagesize())
		note = "vm_stat page size missing — falls back to os.Getpagesize()"
	}
	return MachineMem{
		Total:     total,
		Available: pages * pageSize,
		Source:    "hw.memsize+vm_stat",
		Note:      note,
	}, nil
}

// runVmStat 执行 /usr/bin/vm_stat 并解析可用页合计（超时/解析失败如实返回错误）
func runVmStat() (pages uint64, pageSize uint64, hasPageSize bool, err error) {
	ctx, cancel := context.WithTimeout(context.Background(), memCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/usr/bin/vm_stat")
	cmd.WaitDelay = memCmdWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return 0, 0, false, err
	}
	pages, pageSize, hasPageSize, err = ParseVmStat(string(out))
	return pages, pageSize, hasPageSize, err
}

// ProcessMemory 进程常驻内存：/bin/ps -o rss= 的 KB → 字节（darwin 无 /proc，
// 与 diagnostics processinfo_other.go 的 ps 等价口径同源）。
func ProcessMemory() (ProcessMem, error) {
	ctx, cancel := context.WithTimeout(context.Background(), memCmdTimeout)
	defer cancel()
	cmd := exec.CommandContext(ctx, "/bin/ps", "-o", "rss=", "-p", strconv.Itoa(os.Getpid()))
	cmd.WaitDelay = memCmdWaitDelay
	out, err := cmd.Output()
	if err != nil {
		return ProcessMem{}, err
	}
	fields := strings.Fields(string(out))
	if len(fields) == 0 {
		return ProcessMem{}, errors.New("ps rss output empty")
	}
	kb, err := strconv.ParseUint(fields[len(fields)-1], 10, 64)
	if err != nil {
		return ProcessMem{}, err
	}
	return ProcessMem{RSS: kb * 1024}, nil
}
