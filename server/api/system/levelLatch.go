package system

import (
	"sync"
)

// levelLatch 跨阈值一次性入账的迟滞锁存器（P-20261212-1 从 diskWatchdog.cross
// 抽出，磁盘/内存水位巡检共用判定——同一状态机只写一份，参数随资源分调）。
//
// 状态机（每 key 独立）：
//
//	武装态：warn 档连续 confirm 个巡检点越线才入账（一过性尖峰不报）；
//	       crit 档即时入账（不受 confirm 拖延——严重档不等第二次确认）。
//	已报态：升档即时再报；同档/降档静默（防抖动刷屏）；读数回落到
//	       rearmAt 及以下连续 confirm 点才重新武装——回落带（rearmAt 与
//	       warn 线之间）内计数清零、不重新武装，水位在带内抖动不反复打扰。
//	采样失败 = 本轮跳过、计数不动（调用方本轮不调 observe 即可）。
//
// 磁盘参数 confirm=1 / rearmAt=warn 线：逐点等价于抽离前的「首跨入账、
// 回线即重新武装」（disk_test.go 四个巡检单测原样钉住）；内存参数
// confirm=2 / 回落带 5 个百分点——内存以分钟级抖动，照搬磁盘的「回线即
// 重新武装」会在 75~85% 抖动时最坏每 10 分钟一条（notification.Add 无去重
// 无节流），memwatch.go。
type levelLatch struct {
	mu      sync.Mutex
	confirm int // warn 档入账 / 重新武装所需连续点数（crit 即时，不受此限）

	rearmAt  float64           // 重新武装线（百分点）：读数 ≤ 该线才计入恢复
	notified map[string]string // key -> 已通知档位（warn/crit；缺席=已武装）
	pending  map[string]int    // key -> 武装态 warn 连续越线计数
	recover  map[string]int    // key -> 已报态连续 ≤rearmAt 计数
	rank     func(string) int  // 档位严重度序（levelRank，warn=1 / crit=2）
}

// newLevelLatch 构造锁存器。rearmAt 传入「warn 线 − 回落带」后的绝对线；
// confirm < 1 按 1 处理（防御性：确认语义下限是即时）。
func newLevelLatch(confirm int, rearmAt float64) *levelLatch {
	if confirm < 1 {
		confirm = 1
	}
	return &levelLatch{
		confirm:  confirm,
		rearmAt:  rearmAt,
		notified: map[string]string{},
		pending:  map[string]int{},
		recover:  map[string]int{},
		rank:     levelRank,
	}
}

// observe 单点判定：返回需入账的档位（空串 = 本点不入账）。锁内判定、
// 调用方锁外投递（diskWatchdog.cross 既有次序——add 回调不持锁）。
func (l *levelLatch) observe(key string, pct float64, level string) string {
	l.mu.Lock()
	defer l.mu.Unlock()

	if level == "warn" || level == "crit" {
		if prev, notified := l.notified[key]; notified {
			// 已报态：仍在阈值线上，回落计数清零；升档即时再报，其余静默
			l.recover[key] = 0
			if l.rank(level) > l.rank(prev) {
				l.notified[key] = level
				return level
			}
			return ""
		}
		if level == "crit" {
			// 武装态跨 crit：即时入账（严重档不等确认）
			l.notified[key] = level
			l.pending[key] = 0
			return level
		}
		// 武装态跨 warn：连续 confirm 点才入账
		l.pending[key]++
		if l.pending[key] >= l.confirm {
			l.notified[key] = level
			l.pending[key] = 0
			return level
		}
		return ""
	}

	// ok 档
	if _, notified := l.notified[key]; !notified {
		l.pending[key] = 0 // 武装态：断掉连续越线计数
		return ""
	}
	if pct > l.rearmAt {
		// 回落带内（warn 线下但未到重新武装线）：不重新武装，计数清零
		l.recover[key] = 0
		return ""
	}
	l.recover[key]++
	if l.recover[key] >= l.confirm {
		delete(l.notified, key) // 重新武装：下次跨阈值再报
		l.recover[key] = 0
	}
	return ""
}

// reset 停机时清空武装状态（进程内状态，重启即重建；Stop→Start 循环下
// 不携带旧档位）
func (l *levelLatch) reset() {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.notified = map[string]string{}
	l.pending = map[string]int{}
	l.recover = map[string]int{}
}

// levelRank 档位严重度序（warn=1 / crit=2，ok 不参与比较）
func levelRank(level string) int {
	if level == "crit" {
		return 2
	}
	return 1
}
