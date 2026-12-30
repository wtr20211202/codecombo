package terminal

import "testing"

// StreamOffset 访问器（P-20261216-2 订阅重播种偏移对齐）：native（环在位）
// 返回写入偏移；tmux/无环诚实返回 false——消费方退化接受取数窗口
func TestSessionStreamOffset(t *testing.T) {
	// native 形态：环在位，偏移=累计写入（空环也是有效环——偏移对齐以 E=0 起算）
	s := &Session{scrollback: NewScrollbackWithCapacity(64 * 1024)}
	if off, ok := s.StreamOffset(); !ok || off != 0 {
		t.Fatalf("empty ring StreamOffset = (%d,%v), want (0,true)", off, ok)
	}
	s.scrollback.Write([]byte("abc\n"))
	if off, ok := s.StreamOffset(); !ok || off != 4 {
		t.Fatalf("StreamOffset = (%d,%v), want (4,true)", off, ok)
	}
	s.scrollback.Write([]byte("de\n"))
	if off, ok := s.StreamOffset(); !ok || off != 7 {
		t.Fatalf("StreamOffset after writes = (%d,%v), want (7,true)", off, ok)
	}

	// tmux/无环形态：恒 false（无偏移可对齐，liveterm 退化为接受取数窗口）
	bare := &Session{}
	if _, ok := bare.StreamOffset(); ok {
		t.Fatal("ring-less session must report StreamOffset=false")
	}
}
