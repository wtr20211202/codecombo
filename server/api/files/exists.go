package files

import (
	"fmt"
	"net/http"
	"os"

	shared "codecombo/server/api/shared"

	"github.com/gin-gonic/gin"
)

// filesExistsMaxPaths 单次批量存在性核实的路径上限：消费方是前端布局恢复链
// （uiState editor.openFiles/splitFiles 打开清单），常规量级为个位数到几十条；
// 上限只防畸形调用方一次扔海量路径逐个 stat。超出显式 400 而非静默截断——
// 逐条布尔契约不允许缺席，截断会让消费方把未核实条目误判为「不存在」
const filesExistsMaxPaths = 1000

// FilesExists POST /api/projects/:id/files/exists
// 批量存在性核实（P-20261213-1 定向修复）：body {paths:[...]} →
// 200 {"data": {"<path>": true|false}}。
//
// 为什么要有这个端点：布局恢复（useLayoutBootstrap）按持久化清单逐路径
// openFileByPath，清单里残留已删除文件（e2e afterAll 清夹具 / agent / 外部
// 流程删除）时每路径产生 file-policy + file 两个 404——instance-switch-
// regression 的零 API 错误不变式因此红。既有单路径查询（file-policy/file/
// stat）对缺失目标都以 4xx 应答（读内容端点本来就该如此），缺「不产生 4xx
// 的存在性查询」；本端点补齐：查询面恒 200，缺失与否由逐条布尔承载。
//
// 判定口径：SafeJoinProject 通过且 os.Stat 成功且非目录 = true。目录算不存在
// ——编辑器打开链对目录回 400「path is a directory」，同为恢复链要避免的
// 4xx；stat 其余失败（权限/IO）同样 false：此时打开链同态必败，提前剔除与
// 打开后失败收敛到同一终态。请求体内路径原样作响应键（含空串/越界段——
// 越界 SafeJoinProject 拒绝即 false），消费方按入参 1:1 对位，不做归一改写
func FilesExists(c *gin.Context) {
	p := shared.GetProjectFromContext(c)
	if p == nil {
		return
	}
	var req struct {
		Paths []string `json:"paths"`
	}
	if err := c.ShouldBindJSON(&req); err != nil {
		shared.ErrorWithCode(c, shared.CodeFilesPayloadInvalid, "File operation failed", err)
		return
	}
	if len(req.Paths) == 0 {
		shared.ErrorWithCode(c, shared.CodeFilesPathRequired, "paths is required", nil)
		return
	}
	if len(req.Paths) > filesExistsMaxPaths {
		shared.ErrorWithCode(c, shared.CodeFilesPayloadInvalid, "File operation failed",
			fmt.Errorf("paths exceeds batch limit (%d > %d)", len(req.Paths), filesExistsMaxPaths))
		return
	}
	out := make(map[string]bool, len(req.Paths))
	for _, rel := range req.Paths {
		exists := false
		if rel != "" {
			if absPath, err := SafeJoinProject(p.Path, rel); err == nil {
				if info, serr := os.Stat(absPath); serr == nil && !info.IsDir() {
					exists = true
				}
			}
		}
		out[rel] = exists
	}
	c.JSON(http.StatusOK, gin.H{"data": out})
}
