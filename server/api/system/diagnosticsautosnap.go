package system

import (
	"net/http"

	"codecombo/server/config"
	"codecombo/server/diagnostics"

	"github.com/gin-gonic/gin"
)

// 诊断自动快照读取面（P-20261127-6 S5）：周期落盘的内存态证据存档
// （$DATA_DIR/diagnostics/auto/snap-<ts>.json）的只读端点——agent 判读崩溃/
// 间歇故障时直取最近快照对比（崩溃后第一时间取证，而非等用户手动导出）。
//
//	GET /api/system/diagnostics/auto-snapshots         清单（时刻/大小/触发源/
//	                                                   stall 上下文标记+占用汇总）
//	GET /api/system/diagnostics/auto-snapshots/latest  下载最新一份 JSON
//
// 鉴权：继承 /api 四件套（router.go 组中间件；与 diagnostics/export 同级管理面
// ——快照内容与包内 state/* 同源同脱敏面）。latest 只服务固定文件名（服务端
// 从盘面解析最新 snap-*.json），无按名遍历面。
//
// 读方容错契约（评审 A2①）：盘上无快照/最新文件损坏 → latest 回 404 JSON
//（err=absent + reason），清单里以 corrupt 计数浮出——绝不 500；「缺席即证据」。

// DiagnosticsAutoSnapshots GET /api/system/diagnostics/auto-snapshots
func DiagnosticsAutoSnapshots(c *gin.Context) {
	rep := diagnostics.AutoSnapshotList(config.DataDir())
	c.Header("Cache-Control", "no-store")
	c.JSON(http.StatusOK, gin.H{"data": rep})
}

// DiagnosticsAutoSnapshotLatest GET /api/system/diagnostics/auto-snapshots/latest
func DiagnosticsAutoSnapshotLatest(c *gin.Context) {
	latest := diagnostics.LatestAutoSnapshot(config.DataDir())
	if len(latest.Content) == 0 {
		c.Header("Cache-Control", "no-store")
		c.JSON(http.StatusNotFound, gin.H{"err": "absent", "msg": latest.Reason})
		return
	}
	// 文件名是服务端从盘面解析的固定形态（snap-<时间戳>.json，无用户输入），
	// 直接作为下载名安全
	c.Header("Content-Type", "application/json")
	c.Header("Content-Disposition", "attachment; filename="+latest.Name)
	c.Header("Cache-Control", "no-store")
	c.Data(http.StatusOK, "application/json", latest.Content)
}
