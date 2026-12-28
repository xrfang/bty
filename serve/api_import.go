package serve

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
)

// handleImportPreview POST /api/import/preview - 解析上传的 zip，返回导入预览清单。
// multipart 字段 file；zip 体积上限 50MB（与导出同值）。
func handleImportPreview(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	entries, _, _, reply := readImportRequest(r)
	if reply != nil {
		return reply
	}
	return hap.Reply(http.StatusOK).WithData(map[string]any{"entries": entries})
}

// importResult 是导入执行报告中的单条结果。
type importResult struct {
	Name   string `json:"name"`
	Type   string `json:"type"`
	Result string `json:"result"` // success | failed | skipped
	Reason string `json:"reason,omitempty"`
}

// readImportRequest 从 multipart 请求中读取 zip 与 decisions，解析出条目与载荷。
// 返回的 reply 非 nil 表示请求本身非法（直接作为 handler 返回值）。
func readImportRequest(r *http.Request) ([]importEntry, map[string]*importPayload, map[string]string, any) {
	uid := uidFromRequest(r)
	if uid == 0 {
		return nil, nil, nil, hap.Reply(http.StatusUnauthorized).WithHelp("未登录")
	}
	login := LoginOf(uid)
	admin := isAdminLogin(login)
	f, _, err := r.FormFile("file")
	if err != nil {
		return nil, nil, nil, hap.Reply(http.StatusBadRequest).WithHelp("缺少 multipart 文件字段 file")
	}
	defer f.Close()
	data, err := io.ReadAll(io.LimitReader(f, importSizeLimit+1))
	if err != nil {
		return nil, nil, nil, hap.Reply(http.StatusBadRequest).WithHelp("读取上传内容失败: %v", err)
	}
	if int64(len(data)) > importSizeLimit {
		return nil, nil, nil, hap.Reply(http.StatusBadRequest).WithHelp("zip 体积超过 50MB 上限")
	}
	entries, payloads, err := parseImportZip(data, login, admin)
	if err != nil {
		return nil, nil, nil, hap.Reply(http.StatusBadRequest).WithHelp("%v", err)
	}
	// decisions：可选 JSON 对象 map[name]→"skip"|"overwrite"，仅对冲突条目生效
	decisions := map[string]string{}
	if raw := r.FormValue("decisions"); raw != "" {
		if err := json.Unmarshal([]byte(raw), &decisions); err != nil {
			return nil, nil, nil, hap.Reply(http.StatusBadRequest).WithHelp("decisions 字段不是合法的 JSON 对象: %v", err)
		}
	}
	return entries, payloads, decisions, nil
}

// importSkillDir 把 zip 中的单个 skill 文件集交给共享底层原子写入。
func importSkillDir(p *importPayload, name string) error {
	files := skillWriteFiles{}
	for _, it := range p.files {
		data, err := readZipEntry(it.f)
		if err != nil {
			return err
		}
		files[it.rel] = data
	}
	return importSkillFilesPayload("", name, files)
}

// handleImportExecute POST /api/import - 执行导入。multipart 字段：file（zip）、
// decisions（可选，JSON 对象 map[name]→"skip"|"overwrite"，仅对冲突条目生效，
// 缺省按 skip 处理冲突项）。逐条独立执行，任一失败不中断；部分成功仍返回 200 + 汇总报告。
func handleImportExecute(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	entries, payloads, decisions, reply := readImportRequest(r)
	if reply != nil {
		return reply
	}
	login := prefScope(LoginOf(uidFromRequest(r)))
	report := []importResult{}
	for _, e := range entries {
		res := importResult{Name: e.Name, Type: e.Type}
		switch {
		case e.Status == "invalid" || e.Status == "permission-denied":
			// invalid/permission-denied 条目不参与 decisions，直接记失败（错误禁止静默）
			res.Result = "failed"
			res.Reason = e.Reason
		case e.Status == "conflict" && decisions[e.Name] != "overwrite":
			// 冲突条目缺省按 skip 处理；仅 decisions 明确 overwrite 才覆盖
			res.Result = "skipped"
			res.Reason = "目标已存在同名条目，按 skip 处理"
		default:
			p := payloads[e.Name]
			var err error
			switch {
			case p == nil:
				err = fmt.Errorf("条目内容缺失")
			case e.Type == "pref":
				// admin→login=''（全局行），普通用户→本人；upsert 整条替换，运行期字段由 savePref 默认初始化
				err = savePref(login, e.Name, e.Title, p.prefBody)
			case isAdminLogin(LoginOf(uidFromRequest(r))):
				err = importSkillDir(p, e.Name)
			default:
				err = fmt.Errorf("权限不足")
			}
			if err != nil {
				res.Result = "failed"
				res.Reason = err.Error()
			} else {
				res.Result = "success"
			}
		}
		report = append(report, res)
	}
	// 部分成功/全部失败都不是请求失败：一律 200 + 汇总报告
	return hap.Reply(http.StatusOK).WithData(map[string]any{"report": report})
}

func registerImport() {
	hap.Register(api.New("/api/import/preview").WithHandlers(
		handler.POST().WithActions(requireLogin, handleImportPreview).WithHelp("解析导入 zip，返回预览清单（multipart 字段 file）"),
	))
	hap.Register(api.New("/api/import").WithHandlers(
		handler.POST().WithActions(requireLogin, handleImportExecute).WithHelp("执行导入（multipart：file=zip，decisions=可选 JSON 冲突决策）"),
	))
}
