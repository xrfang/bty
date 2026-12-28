package serve

import (
	"go.xrfang.cn/act"
)

func isSystemInitialized() bool {
	var count int
	act.Assert(cf.DB().QueryRow("SELECT COUNT(*) FROM users").Scan(&count))
	return count > 0
}
