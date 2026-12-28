package serve

import (
	"database/sql"
	"encoding/json"

	"bty/internal/gwproto"
)

// buildSyncData 打包本库全局（owner_uid=0）vendors + models，作为跨 agent 配置复制的源端 dump。
// 用户私有的供应商/模型属于个人配置，不进入 dump（不外流）。
// 含 api_key/extra_hdr 等敏感字段：/conn 通道仅存在于互信的 gateway 与已注册
// agent 之间，此处不做脱敏。
func buildSyncData(db *sql.DB) (gwproto.SyncDataData, error) {
	out := gwproto.SyncDataData{
		SchemaVersion: gwproto.SyncSchemaVersion,
		Vendors:       []gwproto.SyncVendor{},
		Models:        []gwproto.SyncModel{},
	}
	vrows, err := db.Query(`SELECT name, base_url, api_key, charge_by, extra_hdr, is_active FROM vendors WHERE owner_uid=0 ORDER BY id`)
	if err != nil {
		return out, err
	}
	defer vrows.Close()
	for vrows.Next() {
		var v gwproto.SyncVendor
		var extraHdr string
		if err := vrows.Scan(&v.Name, &v.BaseURL, &v.APIKey, &v.ChargeBy, &extraHdr, &v.IsActive); err != nil {
			return out, err
		}
		if extraHdr == "" {
			extraHdr = "{}"
		}
		v.ExtraHdr = json.RawMessage(extraHdr)
		out.Vendors = append(out.Vendors, v)
	}
	if err := vrows.Err(); err != nil {
		return out, err
	}

	mrows, err := db.Query(`SELECT v.name, v.charge_by, m.name, m.image, m.thinking, m.dialect,
		m.context_size, m.is_active, m.price_input, m.price_cached, m.price_output
		FROM models m JOIN vendors v ON v.id = m.vendor_id WHERE v.owner_uid=0 ORDER BY v.id, m.id`)
	if err != nil {
		return out, err
	}
	defer mrows.Close()
	for mrows.Next() {
		var m gwproto.SyncModel
		if err := mrows.Scan(&m.VendorName, &m.VendorChargeBy, &m.Name, &m.Image, &m.Thinking,
			&m.Dialect, &m.ContextSize, &m.IsActive, &m.PriceInput, &m.PriceCached, &m.PriceOutput); err != nil {
			return out, err
		}
		out.Models = append(out.Models, m)
	}
	return out, mrows.Err()
}
