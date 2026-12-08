package config

import "testing"

// 诊断自动快照周期边界（P-20261127-6）：指针区分「未配置」（默认开 6h）与
// 「显式 0=关」——裸 int 会让旧配置缺字段被误读成关，指针语义是本键的立足点

func TestAgentDiagAutoSnapshotMinOrDefault(t *testing.T) {
	if got := (&ServerConfig{}).AgentDiagAutoSnapshotMinOrDefault(); got != 360 {
		t.Fatalf("unset = %d, want 360 (default ON, behavior change declared)", got)
	}
	zero := 0
	if got := (&ServerConfig{AgentDiagAutoSnapshotMin: &zero}).AgentDiagAutoSnapshotMinOrDefault(); got != 0 {
		t.Fatalf("explicit 0 = %d, want 0 (explicit off must survive)", got)
	}
	sixty := 60
	if got := (&ServerConfig{AgentDiagAutoSnapshotMin: &sixty}).AgentDiagAutoSnapshotMinOrDefault(); got != 60 {
		t.Fatalf("explicit 60 = %d", got)
	}
	cap := MaxAgentDiagAutoSnapshotMin
	if got := (&ServerConfig{AgentDiagAutoSnapshotMin: &cap}).AgentDiagAutoSnapshotMinOrDefault(); got != cap {
		t.Fatalf("upper bound = %d", got)
	}
	for _, bad := range []int{-1, -360, MaxAgentDiagAutoSnapshotMin + 1} {
		v := bad
		if got := (&ServerConfig{AgentDiagAutoSnapshotMin: &v}).AgentDiagAutoSnapshotMinOrDefault(); got != 360 {
			t.Fatalf("dirty %d = %d, want fallback 360 (read side never rejects)", bad, got)
		}
	}
}

func TestAgentDiagAutoSnapshotMinValid(t *testing.T) {
	for _, ok := range []int{0, 1, 60, 360, MaxAgentDiagAutoSnapshotMin} {
		if !AgentDiagAutoSnapshotMinValid(ok) {
			t.Fatalf("%d must be valid", ok)
		}
	}
	for _, bad := range []int{-1, MaxAgentDiagAutoSnapshotMin + 1} {
		if AgentDiagAutoSnapshotMinValid(bad) {
			t.Fatalf("%d must be rejected", bad)
		}
	}
}
