package gateway

import (
	"database/sql"
	"net/http"
	"strings"

	"bty/internal"
	"bty/internal/keyex"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"

	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// authAgentByKey 校验 Bearer apikey，返回 agent 名；失败返回 nil。
// 与 /conn 相同链路：keyex 摘要后按 key_hash 比对。
func authAgentByKey(db *sql.DB, r *http.Request) string {
	authz := r.Header.Get("Authorization")
	const prefix = "Bearer "
	if !strings.HasPrefix(authz, prefix) {
		return ""
	}
	apiKey := strings.TrimSpace(authz[len(prefix):])
	if apiKey == "" {
		return ""
	}
	row := dbop.QueryRow(db, "SELECT name FROM agents WHERE key_hash=?", keyex.HashAPIKey(apiKey))
	if row == nil {
		return ""
	}
	return row.Str("name")

}

// handleAgentUpdates 版本清单：每架构按版本降序返回最多 3 条（version + sha256 + size）。
func handleAgentUpdates(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(_ *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if authAgentByKey(db, r) == "" {
			return hap.Reply(http.StatusUnauthorized).WithHelp("invalid api key")
		}
		rows, err := db.Query(`SELECT version, arch, sha256, length(blob) FROM artifacts`)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		defer rows.Close()
		perArch := map[string][]map[string]any{}
		for rows.Next() {
			var version, arch, sha string
			var size int64
			if err := rows.Scan(&version, &arch, &sha, &size); err != nil {
				return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
			}
			list := perArch[arch]
			// 插入排序：保持版本降序，最多保留 3 条
			pos := len(list)
			for i, cur := range list {
				if internal.VersionRank(version) > internal.VersionRank(cur["version"].(string)) {
					pos = i
					break
				}
			}
			item := map[string]any{"arch": arch, "version": version, "sha256": sha, "size": size}
			list = append(list, nil)
			copy(list[pos+1:], list[pos:])
			list[pos] = item
			if len(list) > 3 {
				list = list[:3]
			}
			perArch[arch] = list
		}
		updates := []map[string]any{}
		for _, list := range perArch {
			updates = append(updates, list...)
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{"updates": updates})
	}
}

// handleAgentUpdateDownload 按架构下载制品 blob；带 version 参数时下载指定版本，缺省为最新。
func handleAgentUpdateDownload(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(_ *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if authAgentByKey(db, r) == "" {
			return hap.Reply(http.StatusUnauthorized).WithHelp("invalid api key")
		}
		arch := strings.TrimSpace(r.URL.Query().Get("arch"))
		if arch == "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("缺少 arch 参数")
		}
		rows := dbop.Query(db, `SELECT version, sha256, blob FROM artifacts WHERE arch=?`, arch)
		if rows == nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp("query failed")
		}
		defer rows.Close()
		wantVer := strings.TrimSpace(r.URL.Query().Get("version"))
		var bestVer, bestSha string
		var bestBlob []byte
		for rows.Next() {
			var version, sha string
			var blob []byte
			if err := rows.Scan(&version, &sha, &blob); err != nil {
				return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
			}
			if wantVer != "" {
				// 指定版本：精确匹配
				if version != wantVer {
					continue
				}
				bestVer, bestSha, bestBlob = version, sha, blob
				break
			}
			if bestVer == "" || internal.VersionRank(version) > internal.VersionRank(bestVer) {
				bestVer, bestSha, bestBlob = version, sha, blob
			}
		}
		if bestVer == "" {
			if wantVer != "" {
				return hap.Reply(http.StatusNotFound).WithHelp("该架构下无此版本制品")
			}
			return hap.Reply(http.StatusNotFound).WithHelp("该架构暂无制品")
		}
		w.Header().Set("Content-Type", "application/gzip")
		w.Header().Set("X-Artifact-Version", bestVer)
		w.Header().Set("X-Artifact-Sha256", bestSha)
		_, _ = w.Write(bestBlob)
		return nil
	}
}

// apiAgentUpdates 注册 agent 侧升级检查 API 路由。
func apiAgentUpdates(db *sql.DB) {
	hap.Register(api.New("/api/agent/updates").WithHandlers(
		handler.GET().WithActions(handleAgentUpdates(db)).WithHelp("版本清单（apikey 鉴权，每架构最多3条，降序）"),
	))
	hap.Register(api.New("/api/agent/updates/download").WithHandlers(
		handler.GET().WithActions(handleAgentUpdateDownload(db)).WithHelp("按架构下载制品（apikey 鉴权；version 参数可选，缺省最新）"),
	))
}
