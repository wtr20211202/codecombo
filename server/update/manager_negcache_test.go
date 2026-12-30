package update

import (
	"context"
	"errors"
	"sync"
	"sync/atomic"
	"testing"
	"time"
)

// ── 更新检查负缓存 + 并发单飞（P-20261223-5 S3）──
// 覆盖：出网失败记账后退避窗内不再出网（有缓存回缓存、无缓存回上次错误）、
// 退避窗逐次翻倍封顶、skipCache 绕过负缓存、换源清负缓存、并发未命中共享
// 同一次出网。

// negFailingSource 固定失败 + 到达计数（负缓存命中不再出网的断言依据）
type negFailingSource struct {
	hits atomic.Int32
	err  error
}

func (s *negFailingSource) FetchLatest(_ context.Context, _, _ string) (*ReleaseInfo, error) {
	s.hits.Add(1)
	if s.err != nil {
		return nil, s.err
	}
	return &ReleaseInfo{Version: "0.0.9"}, nil
}

// negBlockedSource 阻塞到 release 关闭才应答（并发单飞的观察面：等待者必须
// 停在信号上而不是各付一次拨号）
type negBlockedSource struct {
	hits    atomic.Int32
	release chan struct{}
	info    *ReleaseInfo
	err     error
}

func (s *negBlockedSource) FetchLatest(_ context.Context, _, _ string) (*ReleaseInfo, error) {
	s.hits.Add(1)
	<-s.release
	if s.err != nil {
		return nil, s.err
	}
	return s.info, nil
}

func negManager(t *testing.T, src UpdateSource) *Manager {
	t.Helper()
	m := testManager(t)
	m.cacheDuration = time.Hour
	m.SetSource(src)
	return m
}

func TestNegativeCache_WindowSuppressesRefetch(t *testing.T) {
	src := &negFailingSource{err: errors.New("dial tcp: connection refused")}
	m := negManager(t, src)

	// 首次失败：真实出网 + 记账
	if _, err := m.CheckUpdate(context.Background(), "0.0.1"); err == nil {
		t.Fatal("first call must surface the fetch error")
	}
	if n := src.hits.Load(); n != 1 {
		t.Fatalf("hits = %d, want 1", n)
	}
	// 退避窗内的调用：直接回上次错误，不再出网
	_, err2 := m.CheckUpdate(context.Background(), "0.0.1")
	if err2 == nil || err2.Error() != "dial tcp: connection refused" {
		t.Fatalf("negative window must replay last error, got %v", err2)
	}
	if n := src.hits.Load(); n != 1 {
		t.Fatalf("negative window must not refetch, hits = %d", n)
	}
}

func TestNegativeCache_ServesStaleCacheInWindow(t *testing.T) {
	src := &negFailingSource{}
	m := negManager(t, src)

	// 成功一次建立缓存；随后源转失败且缓存过期（ttl 归零）
	if info, err := m.CheckUpdate(context.Background(), "0.0.1"); err != nil || info.Version != "0.0.9" {
		t.Fatalf("seed success failed: %v", err)
	}
	m.cacheDuration = 0
	src.err = errors.New("dial tcp: i/o timeout")

	// 失败这次本身：stale-on-error 既有语义回落缓存（静默成功）
	if info, err := m.CheckUpdate(context.Background(), "0.0.1"); err != nil || info.Version != "0.0.9" {
		t.Fatalf("failing call must fall back to stale cache: %v", err)
	}
	if n := src.hits.Load(); n != 2 {
		t.Fatalf("failing call must really fetch, hits = %d", n)
	}
	// 退避窗内的调用：回缓存不出网
	if info, err := m.CheckUpdate(context.Background(), "0.0.1"); err != nil || info.Version != "0.0.9" {
		t.Fatalf("negative window must serve cached info: %v", err)
	}
	if n := src.hits.Load(); n != 2 {
		t.Fatalf("negative window must not refetch, hits = %d", n)
	}
}

func TestNegativeCache_SkipCacheBypassesWindow(t *testing.T) {
	src := &negFailingSource{err: errors.New("dial tcp: connection refused")}
	m := negManager(t, src)

	if _, err := m.CheckUpdate(context.Background(), "0.0.1"); err == nil {
		t.Fatal("seed failure")
	}
	// skipCache（手动 ?force=1 走的口）：不读负缓存——真实出网、如实回错误
	if _, err := m.CheckUpdateWithCache(context.Background(), "0.0.1", true); err == nil {
		t.Fatal("skipCache must bypass negative window and surface the error")
	}
	if n := src.hits.Load(); n != 2 {
		t.Fatalf("skipCache must really fetch, hits = %d", n)
	}
	// 失败记账继续升档：窗翻倍
	m.mu.Lock()
	streak := m.failStreak
	m.mu.Unlock()
	if streak != 2 {
		t.Fatalf("failStreak = %d, want 2 (skipCache failures recorded too)", streak)
	}
}

func TestNegativeCache_SetSourceClearsMemory(t *testing.T) {
	src := &negFailingSource{err: errors.New("dial tcp: connection refused")}
	m := negManager(t, src)
	if _, err := m.CheckUpdate(context.Background(), "0.0.1"); err == nil {
		t.Fatal("seed failure")
	}
	if n := src.hits.Load(); n != 1 {
		t.Fatalf("seed hits = %d", n)
	}
	// 换源清负缓存：新源的检查真实出网，不被旧源的退避窗压制
	fresh := &negFailingSource{err: errors.New("dial tcp: connection refused")}
	m.SetSource(fresh)
	if _, err := m.CheckUpdate(context.Background(), "0.0.1"); err == nil {
		t.Fatal("fresh source check must really fetch after SetSource")
	}
	if n := fresh.hits.Load(); n != 1 {
		t.Fatalf("SetSource must clear negative memory, fresh hits = %d", n)
	}
}

func TestNegativeCache_ConcurrentMissesShareOneFetch(t *testing.T) {
	// 失败路径：等待者共享领头者这一次出网，收尾后各自拿到同一错误
	blocked := &negBlockedSource{release: make(chan struct{}), err: errors.New("dial tcp: connection refused")}
	m := negManager(t, blocked)

	const callers = 4
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			_, errs[idx] = m.CheckUpdate(context.Background(), "0.0.1")
		}(i)
	}
	time.Sleep(100 * time.Millisecond) // 全部到齐且领头者阻塞在源上
	if n := blocked.hits.Load(); n != 1 {
		t.Fatalf("concurrent misses must share one fetch, hits = %d", n)
	}
	close(blocked.release)
	wg.Wait()
	for i, err := range errs {
		if err == nil || err.Error() != "dial tcp: connection refused" {
			t.Fatalf("caller %d got %v, want the shared fetch error", i, err)
		}
	}
	if n := blocked.hits.Load(); n != 1 {
		t.Fatalf("waiters must not refetch after wake, hits = %d", n)
	}
	// 收尾后的顺序调用：负缓存窗内不再出网
	if _, err := m.CheckUpdate(context.Background(), "0.0.1"); err == nil {
		t.Fatal("negative window must replay the error")
	}
	if n := blocked.hits.Load(); n != 1 {
		t.Fatalf("sequential call must hit negative cache, hits = %d", n)
	}
}

func TestNegativeCache_ConcurrentMissesShareOneSuccess(t *testing.T) {
	blocked := &negBlockedSource{release: make(chan struct{}), info: &ReleaseInfo{Version: "0.0.9"}}
	m := negManager(t, blocked)

	const callers = 4
	infos := make([]*ReleaseInfo, callers)
	errs := make([]error, callers)
	var wg sync.WaitGroup
	for i := 0; i < callers; i++ {
		wg.Add(1)
		go func(idx int) {
			defer wg.Done()
			infos[idx], errs[idx] = m.CheckUpdate(context.Background(), "0.0.1")
		}(i)
	}
	time.Sleep(100 * time.Millisecond)
	if n := blocked.hits.Load(); n != 1 {
		t.Fatalf("concurrent misses must share one fetch, hits = %d", n)
	}
	close(blocked.release)
	wg.Wait()
	for i := range infos {
		if errs[i] != nil || infos[i] == nil || infos[i].Version != "0.0.9" {
			t.Fatalf("caller %d got info=%v err=%v, want shared success", i, infos[i], errs[i])
		}
	}
	if n := blocked.hits.Load(); n != 1 {
		t.Fatalf("waiters must be served from cache, hits = %d", n)
	}
}

func TestNegBackoffWindow(t *testing.T) {
	// 10 分钟起、逐次翻倍、6 小时封顶；streak 0/负值按基础窗（防御面）
	if got := negBackoffWindow(1); got != 10*time.Minute {
		t.Errorf("streak 1 = %v", got)
	}
	if got := negBackoffWindow(2); got != 20*time.Minute {
		t.Errorf("streak 2 = %v", got)
	}
	if got := negBackoffWindow(3); got != 40*time.Minute {
		t.Errorf("streak 3 = %v", got)
	}
	if got := negBackoffWindow(4); got != 80*time.Minute {
		t.Errorf("streak 4 = %v", got)
	}
	if got := negBackoffWindow(100); got != negCacheMax {
		t.Errorf("streak 100 must cap at %v, got %v", negCacheMax, got)
	}
	if got := negBackoffWindow(0); got != negCacheBase {
		t.Errorf("streak 0 = %v", got)
	}
}
