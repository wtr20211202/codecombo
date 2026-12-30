package terminal

import (
	"sync"
	"time"
)

// 终端 WS attach 回放计时（P-20261223-8 S4）：「重连后多久才能看到历史」此前
// 只有分帧路径的一行观测日志（ws_attach.go），单帧路径零记录、跨连接无累计面
// ——排障时只能拿连接/关闭时间戳估算。本环把每次 scrollback 重放的字节数/
// 帧数/耗时记进内存小环（两条路径都记：单帧与分帧；size==0 早退不记——没有
// 重放发生，「0 耗时」是诚实值），随诊断包导出 state/ws-attach.json。
//
// 纪律：纯内存观测态重启清空、零落盘（与进程内时间线环同口径）；绝不记录
// 会话 id / 输出内容——回放的原始字节是终端输出，一个字节都不进本环，
// 这里只有「多大/几帧/多久」。

// wsAttachRingCapacity 回放样本环容量（attach/重连事件级，64 条覆盖回溯窗）
const wsAttachRingCapacity = 64

// WSAttachSample 一次 scrollback 重放的计时样本
type WSAttachSample struct {
	// At 重放完成时刻
	At string `json:"at"`
	// Bytes 实际发出的重放字节数（单帧路径按实读量计——reader 窗口前缀被
	// 并发写入覆盖时可能小于缓冲 Len）
	Bytes int `json:"bytes"`
	// Frames 发出的 WS 帧数（单帧=1；分帧=块数）
	Frames int `json:"frames"`
	// DurationMS 重放总耗时（含读齐/分块循环与全部写出）
	DurationMS int64 `json:"durationMs"`
	// Chunked 分帧路径（>256KB 触发）；单帧路径不带此标记
	Chunked bool `json:"chunked,omitempty"`
	// Failed 写出中途失败（对端断开/写 deadline 超时）——重放没送完
	Failed bool `json:"failed,omitempty"`
}

// WSAttachStats state/ws-attach.json 顶层结构（诊断包注入面导出）
type WSAttachStats struct {
	GeneratedAt string           `json:"generatedAt"`
	Capacity    int              `json:"capacity"`
	Count       int              `json:"count"`
	Dropped     int64            `json:"dropped,omitempty"`
	Samples     []WSAttachSample `json:"samples"`
	Note        string           `json:"note"`
}

var wsAttachState struct {
	mu   sync.Mutex
	ring []WSAttachSample
	// dropped 环满挤掉的样本数（覆盖式写入惯例）
	dropped int64
}

// recordWSAttachReplay 记一条重放样本（sendScrollbackReplay 两路径收口调用；
// 失败样本同样入环——「重放写到一半断了多久」本身就是弱网证据）
func recordWSAttachReplay(bytes, frames int, d time.Duration, chunked, failed bool) {
	s := WSAttachSample{
		At:         time.Now().Format("2006-01-02T15:04:05.000Z07:00"),
		Bytes:      bytes,
		Frames:     frames,
		DurationMS: d.Milliseconds(),
		Chunked:    chunked,
		Failed:     failed,
	}
	wsAttachState.mu.Lock()
	defer wsAttachState.mu.Unlock()
	if len(wsAttachState.ring) >= wsAttachRingCapacity {
		copy(wsAttachState.ring, wsAttachState.ring[1:])
		wsAttachState.ring[len(wsAttachState.ring)-1] = s
		wsAttachState.dropped++
		return
	}
	wsAttachState.ring = append(wsAttachState.ring, s)
}

// WSAttachStatsSnapshot 回放计时环快照（诊断注入面；服务未发生过重放=
// Count 0 + 空 Samples——是「0 次」不是「没采」）
func WSAttachStatsSnapshot() WSAttachStats {
	wsAttachState.mu.Lock()
	defer wsAttachState.mu.Unlock()
	doc := WSAttachStats{
		GeneratedAt: time.Now().Format(time.RFC3339),
		Capacity:    wsAttachRingCapacity,
		Count:       len(wsAttachState.ring),
		Dropped:     wsAttachState.dropped,
		Samples:     []WSAttachSample{},
		Note: "terminal WS scrollback replay timings (per attach/reconnect): bytes/frames/duration. " +
			"size==0 early-return (nothing to replay) is NOT recorded — an empty ring means no replay " +
			"happened yet in this process lifetime. No session ids, no output bytes — magnitudes only",
	}
	doc.Samples = append(doc.Samples, wsAttachState.ring...)
	return doc
}
