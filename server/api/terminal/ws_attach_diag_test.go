package terminal

import (
	"testing"
)

// 回放计时环测试（P-20261223-8 S4）：单帧/分帧两路径各记一条；size==0 早退
// 不记。夹具复用 replay_stream_test.go 的 replayWSPair/readAllFrames（本包
// 测试基建）。
func TestWSAttachRingRecordsBothReplayPaths(t *testing.T) {
	wsAttachState.mu.Lock()
	wsAttachState.ring = nil
	wsAttachState.dropped = 0
	wsAttachState.mu.Unlock()
	t.Cleanup(func() {
		wsAttachState.mu.Lock()
		wsAttachState.ring = nil
		wsAttachState.dropped = 0
		wsAttachState.mu.Unlock()
	})

	conn, client := replayWSPair(t)
	done := make(chan error, 1)

	// ① 单帧路径（≤256KB）
	hello := []byte("hello-scrollback")
	go func() { done <- sendScrollbackReplay(conn, hello, nil) }()
	readAllFrames(t, client, len(hello))
	if err := <-done; err != nil {
		t.Fatalf("single-frame replay: %v", err)
	}

	// ② size==0 早退：不记样本
	if err := sendScrollbackReplay(conn, nil, nil); err != nil {
		t.Fatalf("empty replay: %v", err)
	}

	// ③ 分帧路径（>256KB；readAllFrames 顺带回报帧数供交叉对账）
	big := make([]byte, replaySingleFrameMax+replayChunkBytes/2)
	for i := range big {
		big[i] = byte('a' + i%26)
	}
	go func() { done <- sendScrollbackReplay(conn, big, nil) }()
	_, clientFrames := readAllFrames(t, client, len(big))
	if err := <-done; err != nil {
		t.Fatalf("chunked replay: %v", err)
	}

	doc := WSAttachStatsSnapshot()
	if doc.Count != 2 {
		t.Fatalf("ring count = %d, want 2 (empty replay must not be recorded)", doc.Count)
	}
	single, chunked := doc.Samples[0], doc.Samples[1]
	if single.Chunked || single.Frames != 1 || single.Bytes != len(hello) || single.Failed {
		t.Fatalf("single-frame sample wrong: %+v", single)
	}
	// 本机回放 <1ms 时 DurationMS=0 是诚实值（毫秒分辨率），不设下限断言
	if !chunked.Chunked || chunked.Frames < 2 || chunked.Bytes != len(big) || chunked.Failed {
		t.Fatalf("chunked sample wrong: %+v", chunked)
	}
	if chunked.Frames != clientFrames {
		t.Fatalf("server frames %d != client frames %d", chunked.Frames, clientFrames)
	}
}
