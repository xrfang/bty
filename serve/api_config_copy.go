package serve

import (
	"encoding/json"
	"net/http"
	"time"

	"bty/internal/gwproto"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// syncRPCTimeout 覆盖 HTTP -> WS 往返 -> 源 agent 打包 -> 原路返回的全程预算。
const syncRPCTimeout = 15 * time.Second

// handleCopySources GET /api/config/copy/sources — 列出可复制的源 agent。
// gateway 查 agents 表直答，不含发起方自身。
func handleCopySources(_ *arg.Args, _ http.ResponseWriter, _ *http.Request) any {
	env, err := gwRequest(gwproto.TypeSyncListAgents, "", nil, syncRPCTimeout)
	if err != nil {
		return hap.Reply(http.StatusServiceUnavailable).WithHelp("%s", err.Error())
	}
	if env.Type == gwproto.TypeSyncError {
		return syncErrorReply(env)
	}
	var reply gwproto.SyncAgentsReplyData
	if err := json.Unmarshal(env.Data, &reply); err != nil {
		return hap.Reply(http.StatusBadGateway).WithHelp("gateway 应答格式错误")
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"agents": reply.Agents})
}

// handleCopyConfig POST /api/config/copy — 从源 agent 复制全部 vendor/model
// 配置并导入本地库。同步等待 WS 往返，超时见 syncRPCTimeout。
func handleCopyConfig(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	source := arg.Get[string](a, "source_agent")
	login := arg.Get[string](a, "source_login")
	passwd := arg.Get[string](a, "source_passwd")
	env, err := gwRequest(gwproto.TypeSyncFetch, source,
		gwproto.SyncFetchData{SchemaVersion: gwproto.SyncSchemaVersion, Login: login, Passwd: passwd}, syncRPCTimeout)
	if err != nil {
		return hap.Reply(http.StatusServiceUnavailable).WithHelp("%s", err.Error())
	}
	if env.Type == gwproto.TypeSyncError {
		return syncErrorReply(env)
	}
	var dump gwproto.SyncDataData
	if err := json.Unmarshal(env.Data, &dump); err != nil {
		return hap.Reply(http.StatusBadGateway).WithHelp("源 agent 应答格式错误")
	}
	// 本节点版本低于源端时拒绝导入，防止旧 schema 静默写坏本地 DB
	if dump.SchemaVersion > gwproto.SyncSchemaVersion {
		return hap.Reply(http.StatusConflict).WithHelp(
			"源 agent 的配置格式较新（v%d），本节点（v%d）无法导入，请先升级",
			dump.SchemaVersion, gwproto.SyncSchemaVersion)
	}
	return hap.Reply(http.StatusOK).WithData(importSyncData(&dump))
}

// importSyncData 单事务导入 dump：vendor/model 均按身份键 upsert（命中覆盖、
// 未命中插入），绝不删除本地已有数据。导入的 vendor 一律落全局（owner_uid=0），
// 因此身份键只在全局范围内查重。先 vendor 后 model，并维护
// (vendor_name, charge_by) -> 本地 vendor id 的映射。SQL 错误由 dbop panic，
// 经 dbop.Begin 的 done 回滚后向上传播。
func importSyncData(dump *gwproto.SyncDataData) map[string]int {
	stats := map[string]int{
		"vendors_inserted": 0, "vendors_updated": 0,
		"models_inserted": 0, "models_updated": 0, "models_skipped": 0,
	}
	tx, done := dbop.Begin(cf.DB())
	defer done(nil)

	vendorIDs := map[string]int64{}
	for _, v := range dump.Vendors {
		extraHdr := string(v.ExtraHdr)
		if extraHdr == "" {
			extraHdr = "{}"
		}
		key := v.Name + "\x00" + v.ChargeBy
		if rec := dbop.QueryRow(tx,
			`SELECT id FROM vendors WHERE owner_uid=0 AND name=? AND charge_by=?`, v.Name, v.ChargeBy); rec != nil {
			dbop.Exec(tx, `UPDATE vendors SET base_url=?, api_key=?, extra_hdr=?, is_active=?, updated=? WHERE id=?`,
				v.BaseURL, v.APIKey, extraHdr, v.IsActive, time.Now().Unix(), rec.Int("id"))
			vendorIDs[key] = rec.Int("id")
			stats["vendors_updated"]++
		} else {
			// 复制来的配置一律落全局（owner_uid=0），用户私有配置不经此通道。
			res := dbop.Exec(tx, `INSERT INTO vendors (owner_uid, name, base_url, api_key, charge_by, extra_hdr, is_active)
				VALUES (0,?,?,?,?,?,?)`, v.Name, v.BaseURL, v.APIKey, v.ChargeBy, extraHdr, v.IsActive)
			vendorIDs[key] = dbop.LastInsertId(res)
			stats["vendors_inserted"]++
		}
	}

	for _, m := range dump.Models {
		vid, ok := vendorIDs[m.VendorName+"\x00"+m.VendorChargeBy]
		if !ok {
			// 源 dump 自洽时不会发生；防御性跳过而非中断整个导入
			stats["models_skipped"]++
			continue
		}
		if rec := dbop.QueryRow(tx,
			`SELECT id FROM models WHERE vendor_id=? AND name=?`, vid, m.Name); rec != nil {
			dbop.Exec(tx, `UPDATE models SET image=?, thinking=?, dialect=?, context_size=?,
				is_active=?, price_input=?, price_cached=?, price_output=?, updated=? WHERE id=?`,
				m.Image, m.Thinking, m.Dialect, m.ContextSize,
				m.IsActive, m.PriceInput, m.PriceCached, m.PriceOutput, time.Now().Unix(), rec.Int("id"))
			stats["models_updated"]++
		} else {
			dbop.Exec(tx, `INSERT INTO models (vendor_id, name, image, thinking, dialect,
				context_size, is_active, price_input, price_cached, price_output)
				VALUES (?,?,?,?,?,?,?,?,?,?)`,
				vid, m.Name, m.Image, m.Thinking, m.Dialect,
				m.ContextSize, m.IsActive, m.PriceInput, m.PriceCached, m.PriceOutput)
			stats["models_inserted"]++
		}
	}
	return stats
}

func registerConfigCopy() {
	hap.Register(api.New("/api/config/copy/sources").WithHandlers(
		handler.GET().WithActions(requireAdmin, handleCopySources).WithHelp("列出可复制配置的源 agent（同一 gateway 下在线的其他 agent）"),
	))
	hap.Register(api.New("/api/config/copy").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("source_agent").IsRequired().WithHelp("源 agent 名称"),
			param.New[string]("source_login").IsRequired().WithHelp("源 agent 的用户名"),
			param.New[string]("source_passwd").IsRequired().WithHelp("源 agent 的密码"),
		).WithActions(requireAdmin, handleCopyConfig).WithHelp("从源 agent 复制全部 vendor/model 配置并导入本地（须提供源 agent 用户名密码，按身份键覆盖或插入，不删除本地数据）"),
	))
}
