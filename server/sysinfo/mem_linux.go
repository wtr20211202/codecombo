//go:build linux

package sysinfo

import (
	"errors"
	"os"
	"strings"
)

// Linux 内存采集（P-20261212-1）：/proc 主路径零子进程零特权，微秒级文件读。
// 解析在 ParseMeminfo（mem.go，无构建标签可全平台直测）。

// MachineMemory 整机内存水位：/proc/meminfo 的 MemTotal + MemAvailable。
func MachineMemory() (MachineMem, error) {
	b, err := os.ReadFile("/proc/meminfo")
	if err != nil {
		return MachineMem{}, err
	}
	total, avail, note := ParseMeminfo(string(b))
	if total == 0 {
		return MachineMem{}, errors.New("MemTotal not found in /proc/meminfo")
	}
	return MachineMem{
		Total:     total,
		Available: avail,
		Source:    "/proc/meminfo",
		Note:      note,
	}, nil
}

// ProcessMemory 进程常驻内存：/proc/self/status 的 VmRSS（kB → 字节）。
// Private 无 /proc 轻量对应面（smaps 需逐 VMA 求和，成本不可入巡检），恒 0。
func ProcessMemory() (ProcessMem, error) {
	b, err := os.ReadFile("/proc/self/status")
	if err != nil {
		return ProcessMem{}, err
	}
	for _, line := range strings.Split(string(b), "\n") {
		if !strings.HasPrefix(line, "VmRSS:") {
			continue
		}
		kb, ok := firstUint(strings.TrimPrefix(line, "VmRSS:"))
		if !ok {
			return ProcessMem{}, errors.New("VmRSS malformed in /proc/self/status")
		}
		return ProcessMem{RSS: kb * 1024}, nil
	}
	return ProcessMem{}, errors.New("VmRSS not found in /proc/self/status")
}
