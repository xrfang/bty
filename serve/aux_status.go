package serve

import (
	"go.xrfang.cn/dbop/v2"
)

// llmStatus 返回系统就绪状态码：
//
//	0 = 就绪（存在 active 的供应商/模型）
//	1 = 缺少 active 的供应商/模型
//
// 系统任务的模型（自动标题等）只影响对应功能，不构成 chat 页门槛。
func llmStatus() int {
	if nil == dbop.QueryRow(cf.DB(), `SELECT m.id FROM models m,vendors v WHERE
	    m.is_active=1 AND v.is_active=1 AND v.owner_uid=0 AND m.vendor_id=v.id LIMIT 1`) {
		return 1
	}
	return 0
}
