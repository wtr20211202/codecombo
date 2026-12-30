package system

import (
	"fmt"
	"log/slog"
	"os"
	"time"

	"codecombo/server/notification"
	"codecombo/server/store"
)

// 内存水位巡检器（P-20261212-1）：整机内存跨阈值一次性入账通知中心
// （Category system），磁盘水位告警（P-20261002-12）的同族补位。
//
// 迟滞参数比磁盘紧（共享 levelLatch，参数随资源分调）：
//   - 确认 2 点：warn 档连续 2 个巡检点越线才入账（一过性尖峰不报），
//     越 crit 线即时入账（watchdog.crit-immediate 语义在 levelLatch）；
//   - 回落带 5 个百分点：回落到 warn−5%（默认 75%）以下连续 2 点才重新
//     武装——内存以分钟级抖动，照搬磁盘「回线即重新武装」会在 75~85%
//     抖动时最坏每 10 分钟一条（notification.Add 无去重无节流）。
//
// 读数走 S2 节流缓存（resources.go resourcesSnapshot）：巡检与健康端点共用
// 同一样本，巡检不额外 spawn 采集子进程；采样失败=本轮跳过、计数不动。
// macOS 阈值未标定（「已用」含压缩/固定页、常态基线偏高，80/90 可能偏
// 灵敏）——CC_MEM_WARN_PERCENT / CC_MEM_CRIT_PERCENT 可调 + mac 实测标定
// 回填兜底，不臆造平台专属数值。
const (
	// memWatchInterval 巡检周期（与磁盘同 5 分钟：内存变化以分钟计，靠
	// 确认点数与回落带防刷屏，无需更高频）
	memWatchInterval = 5 * time.Minute

	// memWatchConfirm warn 档入账 / 重新武装所需连续点数
	memWatchConfirm = 2

	// memWatchRearmMargin 重新武装线 = warn 线 − 回落带（百分点）
	memWatchRearmMargin = 5.0

	// memWatchKey 锁存器键（整机内存单键；暂缓的按会话归因后续扩展位）
	memWatchKey = "machine"
)

// memWatchdog 内存水位巡检器。sampleFn/addFn 注入点与 diskWatchdog 同款
// （单测造水位数据断言通知构造，真实机器造不出 80%+ 内存水位）
type memWatchdog struct {
	latch    *levelLatch
	sampleFn func() resourcesPayload
	addFn    func(notification.Notification)
}

func newMemWatchdog(sampleFn func() resourcesPayload, addFn func(notification.Notification)) *memWatchdog {
	if sampleFn == nil {
		sampleFn = resourcesSnapshot
	}
	// 重新武装线在构造时定标：env 是进程生命周期常量（启动注入），巡检器
	// 与 memLevelOf 同源（memThresholds）即可
	warn, _ := memThresholds()
	return &memWatchdog{
		latch:    newLevelLatch(memWatchConfirm, warn-memWatchRearmMargin),
		sampleFn: sampleFn,
		addFn:    addFn,
	}
}

// memWatchEnabled 内存巡检开关（CC_MEM_WATCH=off 关闭入账）：e2e 实例默认
// 带 off——notification-center.spec 有不带过滤的 .notify-badge toHaveCount(0)
// 全局断言，巡检在套件中途入账即红（面板卡不受开关影响）
func memWatchEnabled() bool {
	return os.Getenv("CC_MEM_WATCH") != "off"
}

// reset 停机时清空武装状态（进程内状态，重启即重建）
func (w *memWatchdog) reset() {
	w.latch.reset()
}

// patrol 单轮巡检：读 S2 缓存样本、跨阈值入账。投递口与磁盘巡检同构
// （类别偏好过滤/出站广播在 store.Notification.Add 内），未装配时静默跳过
func (w *memWatchdog) patrol() {
	if !memWatchEnabled() {
		return
	}
	add := w.addFn
	if add == nil {
		if store.Get() == nil {
			return
		}
		add = store.Get().Notification.Add
	}
	sample := w.sampleFn()
	m := sample.Machine
	if m == nil {
		// 平台不支持/采样失败/超预算：本轮跳过、计数不动（诚实缺样本，
		// 不拿旧档位或 0 值触发判定）
		return
	}
	if lvl := w.latch.observe(memWatchKey, m.UsedPercent, m.Level); lvl != "" {
		slog.Info("memory watermark crossing", "level", lvl, "usedPercent", m.UsedPercent)
		add(memNotification(m, lvl))
	}
}

// memNotifyTitles 中文兜底标题（桌面通知等非模板消费方）——与磁盘
// diskNotifyTitles 同惯例（阈值字面 80% 与默认档位线一致；env 覆盖阈值时
// 仅 i18n 模板语义，标题兜底不随动，同磁盘现状）
var memNotifyTitles = map[string]string{
	"warn": "内存水位超 80%",
	"crit": "内存告急",
}

// memNotification 跨阈值通知构造：titleKey 随档位走 i18n 模板
// （monitor.memory.notify.warn/crit），Body 承载语言中立明细（占用/可用/
// 总量），MsgParams {pct, free, total} 与磁盘 diskNotification 同构
func memNotification(m *resourcesMachine, level string) notification.Notification {
	ntype := "warning"
	if level == "crit" {
		ntype = "error"
	}
	levelTitle := "warn"
	if level == "crit" {
		levelTitle = "crit"
	}
	return notification.Notification{
		Type:     ntype,
		Category: notification.CategorySystem,
		TitleKey: "monitor.memory.notify." + levelTitle,
		BodyKey:  "monitor.memory.notify." + level + "Body",
		Title:    memNotifyTitles[level],
		Body: fmt.Sprintf("used %.1f%%, available %s (total %s)",
			m.UsedPercent, humanMB(m.AvailableMB), humanMB(m.TotalMB)),
		MsgParams: map[string]any{
			"pct":   fmt.Sprintf("%.1f%%", m.UsedPercent),
			"free":  humanMB(m.AvailableMB),
			"total": humanMB(m.TotalMB),
		},
	}
}
