//go:build !linux && !darwin && !windows

package sysinfo

// 无内存读取源的平台（如 js/wasm、plan9 等）：缺席不是 0——返回 ErrUnsupported
// 让消费方显式降级（展示面显「—」、巡检面跳过该轮），不造零值。
// 注意分支条件不可写成 diagnostics 早期的 `!windows && !linux`——那会把 darwin
// 并进本分支，与 mem_darwin.go 重复定义编译红（P-20261212-1 评审采纳项）。

// MachineMemory 当前平台无整机内存读取源
func MachineMemory() (MachineMem, error) { return MachineMem{}, ErrUnsupported }

// ProcessMemory 当前平台无进程内存读取源
func ProcessMemory() (ProcessMem, error) { return ProcessMem{}, ErrUnsupported }
