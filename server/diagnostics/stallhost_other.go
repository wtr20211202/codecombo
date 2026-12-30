//go:build !linux

package diagnostics

// 非 Linux 停顿补采：宿主现场的数据源（loadavg/PSI/meminfo/status/cgroup/
// diskstats）都是 /proc——Windows/macOS 没有同口径读取面，不硬造跨平台近似值
// （host.json process 段的「不跨平台等值换算」先例同判）。停顿证据退化为
// wall/mono 双钟差本身（StallRecord 既有字段），CaptureFailed 注明缘由。
func stallHostCapturePlatform() *StallHostSnapshot {
	return &StallHostSnapshot{
		CaptureFailed: "host snapshot fields are /proc-based (Linux); on this platform the stall evidence is the wall-vs-monotonic clock pair itself (suspect/durationMs/monoDeltaMs)",
	}
}
