package task

import (
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"uuid"

	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// TaskAccum 任务级 toolcall 沉淀与对话重定向（serve 层实现，task 包不触碰 client）。
type TaskAccum interface {
	// Sink 返回该任务 session 内累积的去重目标快照（已排序）。
	Sink(taskID string) []string
	// Redirect 用新 system + agent 消息重定向下一轮对话。
	Redirect(taskSys, agent string) error
	// Finalize 挂起终态完结段落，由 serve 在本回合结束后落盘（成为下一轮压缩点）。
	Finalize(taskSys string) error
	// TailExchange 返回切换前对话末尾的最后一条用户文本消息与最后一条
	// assistant 文本消息（跳过 tool_calls 轮），供重定向时注入全景，
	// 弥补上下文截断造成的用户意图丢失。任一取不到则为空串。
	TailExchange() (user, asst string)
}

// SessionCtx 会话侧 workdir 上下文，供 task_get 警告与 task_next_step 对齐。
type SessionCtx struct {
	Workdir  string // 当前会话 project home
	Implicit bool   // true=隐式派生 workdir（未 picker 绑定项目）
	// SwitchWorkdir 永久切换会话 home 到 newWorkdir（serve 层实现：
	// 替换 session_paths 的 is_home=1 行 + rebuildSkillIndex + AddRWPath）。
	SwitchWorkdir func(newWorkdir string) error
	// WorkdirValidator 校验 task_new 的 workdir 是否落在允许的根目录之内
	//（serve 层实现：sys.fs_root 非空时拒绝越界路径，为空时恒放行）。
	WorkdirValidator func(workdir string) error
	// EnsureSystemTaskAuth 进入系统任务前重新授权数据目录读写（serve 层实现：
	// tools.AddRWPath(数据目录)，与发起升级时同一口径）。授权不依赖「点升级那一刻」
	// 的进程内状态：服务重启或每轮 setupToolbox 重建后系统任务仍可读写数据目录。
	EnsureSystemTaskAuth func() error
	// AuthorizedDirs 本会话可写目录集合（paths.RW ∪ paths.Home），
	// 供 alignWorkdir 做自动换绑边界校验：换绑会把目标设为可写 home，
	// 故只读目录不得进入该集合，避免经任务换绑提权。
	AuthorizedDirs []string
	// ResolvePath 可选：把路径解析为物理路径（serve 注入 filepath.EvalSymlinks）。
	// 注入后 alignWorkdir 同时校验词法与物理路径，解析失败按 fail-closed 拒绝。
	ResolvePath func(string) (string, error)
}

// Tools 返回 task_* 工具集（task_new / task_plan / task_next_step / task_get / task_update / task_pin / task_list / task_projects / task_doc）。
func Tools(s *Store, acc TaskAccum, sc *SessionCtx) []*tool.Tool {
	return []*tool.Tool{
		newTaskGet(s, sc), newTaskUpdate(s, acc), newTaskPin(s), newTaskList(s), newTaskProjects(s), newTaskDoc(s),
		newTaskNew(s, sc), newTaskPlan(s, acc), newTaskNextStep(s, acc, sc),
	}
}

// alignWorkdir task_next_step 前置拦截：会话 workdir 与任务不一致时按隐式/显式
// 分流——隐式自动永久切换，显式拒绝。返回非空 error 即不推进。
func (s *Store) alignWorkdir(sc *SessionCtx, taskID string) error {
	if sc == nil {
		return nil
	}
	t, err := s.getTask(taskID)
	if err != nil {
		return err
	}
	if t.Workdir == "" { // 定时任务不绑定项目目录：无需对齐，也绝不能用空串切换会话 home
		return nil
	}
	if t.System { // 系统任务 workdir 指向数据目录，任何会话都放行：既不切换 home 也不拦截
		return nil
	}
	if t.Workdir == sc.Workdir {
		return nil
	}
	if !sc.Implicit {
		return fmt.Errorf("当前会话已绑定项目目录 %s，与任务 workdir %s 不一致；请在对应项目会话中执行该任务，或先解除会话目录绑定", sc.Workdir, t.Workdir)
	}
	if sc.SwitchWorkdir == nil {
		return fmt.Errorf("会话 workdir（%s）与任务 workdir（%s）不一致，且无法自动切换", sc.Workdir, t.Workdir)
	}
	// 自动换绑会把目标设为可写 home：目标词法与物理路径都必须落在本会话可写目录集合内，
	// 未授权或解析失败一律拒绝（集合为空时直接 fail-closed，避免无授权校验的裸切换）。
	var physTarget string
	if sc.ResolvePath != nil {
		p, err := sc.ResolvePath(t.Workdir)
		if err != nil {
			return fmt.Errorf("任务 workdir %s 路径解析失败，已拒绝自动切换：%w", t.Workdir, err)
		}
		physTarget = filepath.Clean(p)
	}
	allowed := false
	for _, dir := range sc.AuthorizedDirs {
		if !withinDir(t.Workdir, dir) {
			continue
		}
		if sc.ResolvePath != nil {
			pd, err := sc.ResolvePath(dir)
			if err != nil || !withinDir(physTarget, pd) {
				continue
			}
		}
		allowed = true
		break
	}
	if !allowed {
		return fmt.Errorf("任务 workdir %s 不在本会话已授权目录内，已拒绝自动切换", t.Workdir)
	}
	if err := sc.SwitchWorkdir(t.Workdir); err != nil {
		return fmt.Errorf("自动切换会话 workdir 到 %s 失败：%w", t.Workdir, err)
	}
	sc.Workdir = t.Workdir
	return nil
}

// withinDir 判定 path 是否等于 dir 或位于 dir 之下（按路径分隔符比较，
// 避免 "..data" 这类合法子目录被 ".." 前缀误拒）。
func withinDir(path, dir string) bool {
	p, d := filepath.Clean(path), filepath.Clean(dir)
	if !filepath.IsAbs(p) || !filepath.IsAbs(d) {
		return false
	}
	if p == d {
		return true
	}
	sep := string(filepath.Separator)
	if d == sep {
		return strings.HasPrefix(p, sep)
	}
	return strings.HasPrefix(p, d+sep)
}

// ensureSystemTaskAuth 进入系统任务（task_get / task_next_step）前重新授权数据目录
// 读写：授权回调由 serve 注入，缺失即视为未授权，直接拒绝（fail-closed）。
func (s *Store) ensureSystemTaskAuth(sc *SessionCtx, taskID string) error {
	t, err := s.getTask(taskID)
	if err != nil {
		return err
	}
	if !t.System {
		return nil
	}
	if sc == nil || sc.EnsureSystemTaskAuth == nil {
		return fmt.Errorf("系统任务 %s 需要数据目录授权，但当前会话未注入授权回调", taskID)
	}
	if err := sc.EnsureSystemTaskAuth(); err != nil {
		return fmt.Errorf("系统任务数据目录授权失败：%w", err)
	}
	return nil
}

// ---- 通用响应 ----

func jsonResp(v any) []openai.ContentPart {
	buf, err := json.Marshal(v)
	act.Assert(err)
	return openai.TextContent(string(buf))
}

// errResp 领域错误按契约返回 {"ok":false,"error":...}（非 Go error）。
func errResp(err error) []openai.ContentPart {
	return jsonResp(map[string]any{"ok": false, "error": err.Error()})
}

// newID 生成带类型前缀的 UUID v7（时间有序，利于按创建顺序展示）。
// 前缀（task-/step-/doc-）让 LLM 与人一眼可辨实体类型。
func newID(prefix string) string {
	id := uuid.New()
	return prefix + strings.ReplaceAll(id.String(), "-", "")
}

// ---- task_new ----

func newTaskNew(s *Store, sc *SessionCtx) *tool.Tool {
	return tool.New("task_new", "立项：创建一个全新独立任务（初始 planning、空步骤列表）。"+
		"任务间互不干扰，可多次调用；步骤由 task_plan 写入。").
		Params(
			tool.String("workdir").Desc("项目工作目录（本机文件系统绝对路径，任务归属依据）").Required(),
			tool.String("title").Desc("任务标题").Required(),
			tool.String("description").Desc("任务描述：目标+终态（隐含验收标准）").Required(),
			tool.String("constraints").Desc("约束：规则+禁止项（可选，无约束省略）"),
			tool.Bool("auto_advance").Desc("仅控制执行期步骤间推进方式：false=逐步（默认，每步执行完停下等用户确认）；"+
				"true=自动（开始执行后步骤间不停，遇障碍或需用户决策仍须停下）。"+
				"不控制开工时机：用户说开B类任务，但不要立即执行，auto_advance仍然必须为true"),
		).
		Func(func(r struct {
			Workdir     string `json:"workdir"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Constraints string `json:"constraints"`
			AutoAdvance bool   `json:"auto_advance"`
		}) ([]openai.ContentPart, error) {
			if strings.TrimSpace(r.Title) == "" {
				return errResp(errors.New("title 不能为空")), nil
			}
			if strings.TrimSpace(r.Description) == "" {
				return errResp(errors.New("description 不能为空")), nil
			}
			// 根目录越界校验：sys.fs_root 非空时拒绝落在其外的 workdir
			if err := sc.WorkdirValidator(r.Workdir); err != nil {
				return errResp(err), nil
			}
			syncKey, err := BelongKeyFor(r.Workdir)
			if err != nil {
				return errResp(err), nil
			}
			id := newID("task-")
			// system 恒为 0：系统任务只能由 Store.CreateTask 生成，task_new 不开放该标记
			dbop.Exec(s.db, `INSERT INTO tasks
				(task_id, sync_key, workdir, title, description, constraints, status, auto_advance, system)
				VALUES (?, ?, ?, ?, ?, ?, ?, ?, 0)`,
				id, syncKey, r.Workdir, r.Title, r.Description,
				r.Constraints, StatusPlanning, r.AutoAdvance)
			return jsonResp(map[string]any{
				"ok": true, "task_id": id, "status": StatusPlanning,
			}), nil
		}).Serial()
}

// ---- task_plan ----

func newTaskPlan(s *Store, acc TaskAccum) *tool.Tool {
	return tool.New("task_plan", "写计划（可多次调用）。覆盖语义：parent_step 层所有未执行步骤将被删除"+
		"（planning 期物理删除，running 期标废弃保留记录），再把 steps 追加到该层末尾；其他层不动。"+
		"planning/running 期均可调用；加子步骤要求父步骤为未执行/执行中。").
		Params(
			tool.String("task_id").Desc("任务 ID（task_new 返回）").Required(),
			tool.String("parent_step").Desc("父步骤 step_id（从任务详情/步骤数据获取；省略=顶层）"),
			tool.Array("steps", tool.Object).Required().Desc(
				"步骤数组，每项为对象：{title, description, constraints}；"+
					"title/description 必填，constraints 可选"),
		).
		Func(func(r struct {
			TaskID     string              `json:"task_id"`
			ParentStep string              `json:"parent_step"`
			Steps      []map[string]string `json:"steps"`
		}) ([]openai.ContentPart, error) {
			resp, err := s.taskPlan(r.TaskID, r.ParentStep, r.Steps)
			if err != nil {
				return errResp(err), nil
			}
			// 铁律：只有 task_next_step 允许切换上下文（Redirect 会截断历史，
			// 导致创建任务前的对话丢失）。计划写完的停点门禁由返回体中的
			// awaiting_approval/推进提醒 传达，随对话历史保留，不在此重定向。
			return jsonResp(resp), nil
		}).Serial()
}

func (s *Store) taskPlan(taskID, parentStep string, steps []map[string]string) (any, error) {
	t, err := s.getTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status == StatusDone || t.Status == StatusAbandoned {
		return nil, fmt.Errorf("任务已终态（%s），禁止修改计划", t.Status)
	}
	if len(steps) == 0 {
		return nil, errors.New("steps 不能为空")
	}
	all := s.getSteps(taskID)
	_, byID := stepTree(all)
	// 父步骤校验：必须属于本任务且状态为 0/1
	if parentStep != "" {
		p, ok := byID[parentStep]
		if !ok {
			return nil, fmt.Errorf("parent_step 不存在或不属于该任务: %s", parentStep)
		}
		if p.step.Status != StepPending && p.step.Status != StepRunning {
			return nil, fmt.Errorf("父步骤状态为 %s，禁止添加子步骤（仅未执行/执行中可加）",
				stepStatusName[p.step.Status])
		}
	}
	// 步骤内容校验
	for i, st := range steps {
		if strings.TrimSpace(st["title"]) == "" {
			return nil, fmt.Errorf("steps[%d].title 不能为空", i)
		}
		if strings.TrimSpace(st["description"]) == "" {
			return nil, fmt.Errorf("steps[%d].description 不能为空", i)
		}
	}
	// 追加位置：兄弟最大 position 之后
	maxPos := 0
	for _, st := range all {
		sameParent := (parentStep == "" && !st.ParentStep.Valid) ||
			(parentStep != "" && st.ParentStep.Valid && st.ParentStep.String == parentStep)
		if sameParent && st.Position > maxPos {
			maxPos = st.Position
		}
	}
	// 事务：清掉该层未执行子步骤 + 追加新步骤
	// planning 期物理删除（含子树，避免孤儿步骤）；running 后仅标废弃，保留记录
	tx, done := dbop.Begin(s.db)
	defer done(nil)
	var discarded int64
	removed := map[string]bool{}
	if t.Status == StatusPlanning {
		var ids []string
		for _, st := range all {
			sameLayer := (parentStep == "" && !st.ParentStep.Valid) ||
				(parentStep != "" && st.ParentStep.Valid && st.ParentStep.String == parentStep)
			if !sameLayer || st.Status != StepPending {
				continue
			}
			byID[st.StepID].each(func(n *node) {
				ids = append(ids, n.step.StepID)
				removed[n.step.StepID] = true
			})
		}
		if len(ids) > 0 {
			ph := strings.Repeat("?,", len(ids))
			res := dbop.Exec(tx, "DELETE FROM task_steps WHERE step_id IN ("+ph[:len(ph)-1]+")",
				anySlice(ids)...)
			discarded = dbop.RowsAffected(res)
			// 物理删除后该层 position 从头排
			maxPos = 0
			for _, st := range all {
				if removed[st.StepID] {
					continue
				}
				sameLayer := (parentStep == "" && !st.ParentStep.Valid) ||
					(parentStep != "" && st.ParentStep.Valid && st.ParentStep.String == parentStep)
				if sameLayer && st.Position > maxPos {
					maxPos = st.Position
				}
			}
		}
	} else {
		layerSQL, layerArgs := "task_id=? AND parent_step IS NULL AND status=?", []any{taskID, StepPending}
		if parentStep != "" {
			layerSQL = "task_id=? AND parent_step=? AND status=?"
			layerArgs = []any{taskID, parentStep, StepPending}
		}
		res := dbop.Exec(tx, `UPDATE task_steps SET status=?, result=?, updated=?
			WHERE `+layerSQL, append([]any{StepDiscard, "计划重写，未执行即废弃", time.Now().Unix()}, layerArgs...)...)
		discarded = dbop.RowsAffected(res)
	}
	for i, st := range steps {
		dbop.Exec(tx, `INSERT INTO task_steps
			(step_id, task_id, parent_step, position, title, description, constraints, status)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?)`,
			newID("step-"), taskID, nilIfEmpty(parentStep), maxPos+1+i,
			st["title"], st["description"], st["constraints"], StepPending)
	}
	// 决策点提醒：按 auto_advance 注入推进方式，文案与 taskSystemPrompt 保持一致
	adv := advTextFalse
	if t.AutoAdvance {
		adv = advTextTrue
	}
	return map[string]any{
		"ok": true, "task_id": taskID,
		"discarded": discarded, "added": len(steps),
		"auto_advance":      t.AutoAdvance,
		"awaiting_approval": t.Status == StatusPlanning && !t.AutoAdvance && len(steps) > 0,
		"推进提醒":              adv,
	}, nil
}

// nilIfEmpty 空字符串转 NULL（顶层步骤 parent_step 为 NULL）。
func nilIfEmpty(s string) any {
	if s == "" {
		return nil
	}
	return s
}

// anySlice []string 转 []any（dbop 变参需要）。
func anySlice(ss []string) []any {
	out := make([]any, len(ss))
	for i, s := range ss {
		out[i] = s
	}
	return out
}

// ---- task_next_step ----

func newTaskNextStep(s *Store, acc TaskAccum, sc *SessionCtx) *tool.Tool {
	return tool.New("task_next_step", "任务推进的唯一方式。无 prev_* 参数=定位当前步骤（不记录结果、不推进）；"+
		"带 prev_status/prev_result=记录上一步结果并推进。两种调用行为一致：调用后对话均被重定向，下一轮你会收到注入任务全景的新 system，而非本工具的 JSON 返回。").
		Params(
			tool.String("task_id").Desc("任务 ID").Required(),
			tool.Int("prev_status").Enum(2, 3).Desc(
				"上一步结果：2=成功，3=失败（重试内化于执行中，不触发状态转移）"),
			tool.String("prev_result").Desc(
				"上一步结果说明：成功记录结果，失败记录原因（有 prev_status 时必填）"),
		).
		Func(func(r struct {
			TaskID     string  `json:"task_id"`
			PrevStatus *int    `json:"prev_status"`
			PrevResult *string `json:"prev_result"`
		}) ([]openai.ContentPart, error) {
			// 成对校验：prev_status/prev_result 必须同时出现或同时缺失，缺一硬报错
			if (r.PrevStatus == nil) != (r.PrevResult == nil) {
				return errResp(errors.New("prev_status 与 prev_result 必须成对提供，缺一不可")), nil
			}
			var ps int
			var pr string
			if r.PrevStatus != nil {
				ps, pr = *r.PrevStatus, *r.PrevResult
			}
			// 系统任务先重新授权数据目录，失败即不推进
			if err := s.ensureSystemTaskAuth(sc, r.TaskID); err != nil {
				return errResp(err), nil
			}
			// 会话 workdir 对齐：隐式自动切换、显式拒绝，均不推进
			if err := s.alignWorkdir(sc, r.TaskID); err != nil {
				return errResp(err), nil
			}
			resp, err := s.taskNextStep(r.TaskID, ps, pr)
			if err != nil {
				return errResp(err), nil
			}
			if acc == nil {
				return jsonResp(resp), nil
			}
			// 统一重定向：无参定位与带参汇报行为一致，均结束回合并注入任务全景
			//（Redirect 失败不回滚步骤状态，错误原样返回）
			s.mergeToolCalls(r.TaskID, acc.Sink(r.TaskID))
			respMap, _ := resp.(map[string]any)
			prevID, _ := respMap["prev_step_id"].(string)
			roots, byID := stepTree(s.getSteps(r.TaskID))
			cur := runningStep(roots)
			taskSys, t, err := s.taskSystemPromptFull(r.TaskID, roots, byID, cur, acc.Sink(r.TaskID), prevID)
			if err != nil {
				return nil, err
			}
			// 切换会截断历史：把末尾对话对（用户意图 + 助手最后回应）作为背景
			// 注入全景末尾，避免用户意图随切换丢失
			if u, a := acc.TailExchange(); u != "" || a != "" {
				var tb strings.Builder
				tb.WriteString("\n### 切换前对话末尾（背景参考，非新指令）\n\n")
				if u != "" {
					tb.WriteString("[user] " + truncRunes(u, 2000) + "\n")
				}
				if a != "" {
					tb.WriteString("[assistant] " + truncRunes(a, 2000) + "\n")
				}
				taskSys += tb.String()
			}
			// 返回体兜底携带推进模式，防止注入缺失时模型不知道门禁
			adv := advTextFalse
			if t.AutoAdvance {
				adv = advTextTrue
			}
			respMap["auto_advance"] = t.AutoAdvance
			respMap["推进提醒"] = adv
			respMap["redirected"] = true
			if err := acc.Redirect(taskSys, progressMessage(r.TaskID)); err != nil {
				return nil, err
			}
			return jsonResp(respMap), nil
		}).Serial()
}

// advTextTrue/advTextFalse：auto_advance 两种取值对应的推进文案，taskSystemPrompt 与 task_plan 返回共用。
const (
	advTextTrue  = "当前任务auto_advance=1，一旦开始执行，除非有无法解决的障碍，请一路推进到底，包括你在执行步骤时如果为某个步骤细化写了子步骤也不要停下来征询用户意见或授权。"
	advTextFalse = "当前任务auto_advance=0，在做完每一个步骤后，不得擅自调用task_next_step，必须停下来询问用户对当前步骤还有什么意见，并请用户说\"下一步\"、\"继续\"之类的来推进。"
)

// taskSystemPrompt 组装重定向 system 中的当前任务段落（描述/约束/参考文档标题清单），并返回任务记录。
func (s *Store) taskSystemPrompt(taskID string) (string, Task, error) {
	t, err := s.getTask(taskID)
	if err != nil {
		return "", Task{}, err
	}
	var b strings.Builder
	advFlag := "0"
	if t.AutoAdvance {
		advFlag = "1"
	}
	fmt.Fprintf(&b, "## 当前任务（status=%s，auto_advance=%s）：%s\n\n", t.Status, advFlag, t.Title)
	b.WriteString("任务状态以本行为准；title/description/约束中出现的状态字样可能已过期，一律不可信。\n\n")
	fmt.Fprintf(&b, "%s\n", t.Description)
	if t.AutoAdvance {
		b.WriteString("\n" + advTextTrue + "\n")
	} else {
		if t.Status == StatusPlanning && s.stepCount(taskID) > 0 {
			// 事实记录：计划已写好尚未开工；「先问是否执行」的纪律由工作规范承担，不在此重复为禁令
			b.WriteString("\n阶段：计划已写好，待用户批准执行（本任务尚未开工）。\n")
		}
		b.WriteString("\n" + advTextFalse + "\n")
	}
	if strings.TrimSpace(t.Constraints) != "" {
		fmt.Fprintf(&b, "\n### 约束（业务约束，与任务状态无关）\n\n%s\n", t.Constraints)
	}
	if docs := s.getDocSummaries(taskID); len(docs) > 0 {
		b.WriteString("\n### 参考文档（正文用 task_get 带 doc_id 读取）\n")
		for _, d := range docs {
			fmt.Fprintf(&b, "- %s（doc_id: %s）\n", d.Title, d.DocID)
		}
	}
	return b.String(), t, nil
}

// truncRunes 按字符截断，超长补省略号。
func truncRunes(s string, n int) string {
	if r := []rune(s); len(r) > n {
		return string(r[:n]) + "…"
	}
	return s
}

// taskSystemPromptFull 组装重定向 system：任务头 + 参考文档 + 当前步骤 + 上一步结果 + 步骤清单 + 沉淀。
// roots/byID/cur 由调用方传入（taskNextStep 已查库），避免重复查询。
func (s *Store) taskSystemPromptFull(taskID string, roots []*node, byID map[string]*node, cur *node, targets []string, prevStepID string) (string, Task, error) {
	taskSys, t, err := s.taskSystemPrompt(taskID)
	if err != nil {
		return "", Task{}, err
	}
	var b strings.Builder
	b.WriteString(taskSys)
	if cur == nil {
		// 到这里只剩两种情形：树上没有任何步骤，或所有叶子都已执行完。
		// 有未执行叶子时 cur 不可能是 nil——task_next_step 在 Redirect 前已把它置为执行中并提交。
		if len(roots) == 0 {
			b.WriteString("\n### 当前步骤\n\n当前任务还没有任何计划步骤。请先用 task_plan 写计划，写完后再无参调用 task_next_step 开工。\n")
		} else if t.AutoAdvance {
			b.WriteString("\n### 当前步骤\n\n所有步骤已执行完毕，请用 task_update(status=done) 收尾。\n")
		} else {
			b.WriteString("\n### 当前步骤\n\n所有步骤已执行完毕。请向用户汇报任务结果，待用户确认后再调用 task_update(status=done)。\n")
		}
	} else {
		fmt.Fprintf(&b, "\n### 当前步骤\n\n- step_id: %s\n- 标题: %s\n- 描述: %s\n",
			cur.step.StepID, cur.step.Title, cur.step.Description)
		if strings.TrimSpace(cur.step.Constraints) != "" {
			fmt.Fprintf(&b, "- 约束: %s\n", cur.step.Constraints)
		}
		if prevStepID != "" {
			if pn, ok := byID[prevStepID]; ok && pn.step.Result.Valid {
				if res := strings.TrimSpace(pn.step.Result.String); res != "" {
					fmt.Fprintf(&b, "\n### 上一步结果\n\n%s\n", truncRunes(res, 2000))
				}
			}
		}
		b.WriteString("\n### 步骤清单\n\n")
		walkSteps(&b, roots, byID, cur)
		if t.AutoAdvance {
			b.WriteString("\n执行完本步骤后，调用 task_next_step（带 prev_status/prev_result）汇报并推进；" +
				"不要自行判断任务是否已全部完成，执行期间不要调用 task_update。\n")
		} else {
			b.WriteString("\n执行完本步骤后，向用户汇报结果并停下等待授权，禁止调用 task_next_step；" +
				"用户明确说\"下一步\"、\"继续\"等之后，才可调用 task_next_step（带 prev_status/prev_result）推进。" +
				"执行期间不要调用 task_update。\n")
		}
	}
	if len(targets) > 0 {
		b.WriteString("\n### 涉及文件与命令（步骤间沉淀）\n")
		for _, tg := range targets {
			fmt.Fprintf(&b, "- %s\n", tg)
		}
	}
	return b.String(), t, nil
}

// walkSteps 步骤清单：当前步与祖先链展开，链上各层同级兄弟显示，其余子树折叠（未执行不显示）。
// 当前步只显示标题+状态（详情见「当前步骤」段）；历史步骤结果截断 500 字。
func walkSteps(b *strings.Builder, roots []*node, byID map[string]*node, cur *node) {
	anc := map[string]bool{}
	for p := cur.step.ParentStep; p.Valid; {
		anc[p.String] = true
		pn, ok := byID[p.String]
		if !ok {
			break
		}
		p = pn.step.ParentStep
	}
	var walk func(ns []*node, depth int)
	walk = func(ns []*node, depth int) {
		for _, n := range ns {
			isCur := n.step.StepID == cur.step.StepID
			isAnc := anc[n.step.StepID]
			if !isCur && !isAnc && n.step.Status == StepPending {
				continue
			}
			indent := strings.Repeat("  ", depth)
			if isCur {
				fmt.Fprintf(b, "%s- 【当前】%s（状态：%s）\n", indent,
					n.step.Title, stepStatusName[n.step.Status])
				continue
			}
			fmt.Fprintf(b, "%s- [%s] %s\n", indent, stepStatusName[n.step.Status], n.step.Title)
			if n.step.Result.Valid {
				if res := strings.TrimSpace(n.step.Result.String); res != "" {
					fmt.Fprintf(b, "%s  - **执行结果**：%s\n", indent, truncRunes(res, 500))
				}
			}
			if isAnc {
				walk(n.children, depth+1)
			}
		}
	}
	walk(roots, 0)
}

// mergeToolCalls 任务级沉淀落库：union(库中旧值, session 内快照) 后写回，保证跨 session 保留与幂等。
func (s *Store) mergeToolCalls(taskID string, targets []string) {
	set := map[string]bool{}
	rec := dbop.QueryRow(s.db, `SELECT tool_calls FROM tasks WHERE task_id=?`, taskID)
	if raw := rec.Str("tool_calls"); raw != "" {
		var old []string
		if json.Unmarshal([]byte(raw), &old) == nil {
			for _, t := range old {
				set[t] = true
			}
		}
	}
	for _, t := range targets {
		set[t] = true
	}
	merged := make([]string, 0, len(set))
	for t := range set {
		merged = append(merged, t)
	}
	sort.Strings(merged)
	buf, err := json.Marshal(merged)
	if err != nil {
		return
	}
	dbop.Exec(s.db, `UPDATE tasks SET tool_calls=?, updated=? WHERE task_id=?`, string(buf), time.Now().Unix(), taskID)
}

// progressMessage 组装 agent 驱动消息：仅作上下文载体，任务全景已并入 system 段。
func progressMessage(taskID string) string {
	return fmt.Sprintf("## 任务进度\n\ntask_id: %s\n（任务全景已注入 system，本消息仅为上下文载体）\n", taskID)
}

// currentStepJSON current_step 字段：null 或 {step_id, title, description, constraints, status}。
// 含 description/constraints：LLM 靠它知道当前步要做什么（完整树已对 task_get 默认隐藏）。
func currentStepJSON(n *node) any {
	if n == nil {
		return nil
	}
	return map[string]any{
		"step_id": n.step.StepID, "title": n.step.Title,
		"description": n.step.Description, "constraints": n.step.Constraints,
		"status": n.step.Status,
	}
}

func (s *Store) taskNextStep(taskID string, prevStatus int, prevResult string) (any, error) {
	t, err := s.getTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status == StatusDone || t.Status == StatusAbandoned {
		return nil, fmt.Errorf("任务已终态（%s），不可推进", t.Status)
	}
	if prevStatus == 0 { // 定位/确认模式
		return s.locateCurrent(t)
	}
	// 汇报+转向模式
	if prevStatus != StepSuccess && prevStatus != StepFailed {
		return nil, fmt.Errorf("prev_status 非法：%d（仅 2 成功 / 3 失败）", prevStatus)
	}
	if strings.TrimSpace(prevResult) == "" {
		return nil, errors.New("prev_result 必填（成功记录结果、失败记录原因）")
	}
	if t.Status != StatusRunning {
		return nil, fmt.Errorf("任务处于 %s 状态，请先无参调用 task_next_step 恢复执行", t.Status)
	}
	all := s.getSteps(taskID)
	roots, byID := stepTree(all)
	cur := runningStep(roots)
	// 自愈：task_plan 可向 running 父步骤追加子步骤，父步骤随即变为非叶聚合器，
	// 其 1 不再是执行单元。此时定位第一个未执行叶子作为当前步骤（与定位模式同语义）。
	healed := cur == nil
	if healed {
		cur = firstPendingLeaf(roots)
		if cur == nil {
			return nil, errors.New("没有执行中的步骤")
		}
	}
	tx, done := dbop.Begin(s.db)
	defer done(nil)
	setStatus := func(stepID string, status int) {
		dbop.Exec(tx, `UPDATE task_steps SET status=?, updated=? WHERE step_id=?`, status, time.Now().Unix(), stepID)
	}
	if healed {
		// 无执行单元可汇报，仅把该叶子置为执行中
		setStatus(cur.step.StepID, StepRunning)
		cur.step.Status = StepRunning
		deriveParents(cur, byID, setStatus)
	} else {
		// 标当前步骤 2/3 + 沿祖先链派生父状态
		dbop.Exec(tx, `UPDATE task_steps SET status=?, result=?, updated=? WHERE step_id=?`,
			prevStatus, prevResult, time.Now().Unix(), cur.step.StepID)
		cur.step.Status = prevStatus
		deriveParents(cur, byID, setStatus)
	}
	// 深度优先转向下一个未执行叶子（自愈时当前步骤即为该叶子）
	next := cur
	if !healed {
		next = firstPendingLeaf(roots)
	}
	if next != nil {
		setStatus(next.step.StepID, StepRunning)
		next.step.Status = StepRunning
		deriveParents(next, byID, setStatus)
	}
	resp := map[string]any{
		"ok": true, "task_id": taskID, "task_status": StatusRunning,
		"current_step": currentStepJSON(next),
	}
	if !healed {
		resp["prev_step_id"] = cur.step.StepID
	}
	return resp, nil
}

// locateCurrent 无 prev_* 参数：定位/确认当前步骤。
// planning 开工、onhold 恢复（均转 running），running 查询。
func (s *Store) locateCurrent(t Task) (any, error) {
	all := s.getSteps(t.TaskID)
	roots, byID := stepTree(all)
	var cur *node
	if t.Status == StatusPlanning {
		cur = firstPendingLeaf(roots)
		if cur == nil {
			return nil, errors.New("任务没有可执行步骤，请先用 task_plan 添加")
		}
	} else {
		cur = runningStep(roots)
		if cur == nil { // 自愈：无执行中步骤时定位第一个未执行叶子
			cur = firstPendingLeaf(roots)
		}
	}
	tx, done := dbop.Begin(s.db)
	defer done(nil)
	if t.Status != StatusRunning {
		dbop.Exec(tx, `UPDATE tasks SET status=?, status_reason=NULL, updated=? WHERE task_id=?`,
			StatusRunning, time.Now().Unix(), t.TaskID)
	}
	if cur != nil && cur.step.Status == StepPending {
		dbop.Exec(tx, `UPDATE task_steps SET status=?, updated=? WHERE step_id=?`,
			StepRunning, time.Now().Unix(), cur.step.StepID)
		cur.step.Status = StepRunning
		deriveParents(cur, byID, func(stepID string, status int) {
			dbop.Exec(tx, `UPDATE task_steps SET status=?, updated=? WHERE step_id=?`, status, time.Now().Unix(), stepID)
		})
	}
	return map[string]any{
		"ok": true, "task_id": t.TaskID, "task_status": StatusRunning,
		"current_step": currentStepJSON(cur),
	}, nil
}

// ---- task_get ----
func newTaskGet(s *Store, sc *SessionCtx) *tool.Tool {
	return tool.New("task_get", "返回任务元数据 + 附加文档摘要清单。默认返回 task_id/title/description/constraints/"+
		"auto_advance/status/status_reason/current_step_id/docs 摘要；已订住时另附 pinned:true；带 doc_id 参数时返回该篇附加文档正文。").
		Params(
			tool.String("task_id").Desc("任务 ID").Required(),
			tool.String("doc_id").Desc("附加文档 ID（从默认返回的 docs 清单照抄；提供时仅返回该篇正文）"),
			tool.Bool("steps").Desc("为 true 时额外返回完整步骤树（step_id/title/status/result，"+
				"result 超 4K 字符截断），用于归档分析、回溯终态任务结论；默认 false"),
		).
		Func(func(r struct {
			TaskID string `json:"task_id"`
			DocID  string `json:"doc_id"`
			Steps  bool   `json:"steps"`
		}) ([]openai.ContentPart, error) {
			t, err := s.getTask(r.TaskID)
			if err != nil {
				return errResp(err), nil
			}
			if r.DocID != "" {
				doc, err := s.getDoc(r.TaskID, r.DocID)
				if err != nil {
					return errResp(err), nil
				}
				return jsonResp(map[string]any{
					"ok":      true,
					"task_id": r.TaskID,
					"doc_id":  r.DocID,
					"title":   doc.Title,
					"content": doc.Content,
				}), nil
			}
			resp := map[string]any{
				"ok":           true,
				"task_id":      r.TaskID,
				"title":        t.Title,
				"description":  t.Description,
				"constraints":  t.Constraints,
				"status":       t.Status,
				"auto_advance": t.AutoAdvance,
			}
			if t.StatusReason.Valid && t.StatusReason.String != "" {
				resp["status_reason"] = t.StatusReason.String
			}
			if t.Pinned {
				resp["pinned"] = true
			}
			// 系统任务先重新授权数据目录，失败即不返回任务详情
			if err := s.ensureSystemTaskAuth(sc, r.TaskID); err != nil {
				return errResp(err), nil
			}
			// 会话 workdir 对齐：与 task_next_step 同语义——隐式自动永久切换，显式报错
			var prevWD string
			if sc != nil {
				prevWD = sc.Workdir
			}
			if err := s.alignWorkdir(sc, r.TaskID); err != nil {
				return errResp(err), nil
			}
			if sc != nil && prevWD != sc.Workdir {
				resp["workdir_switched"] = fmt.Sprintf(
					"会话目录已自动永久切换到 %s；文件与沙箱工具现已可访问新目录。"+
						"system-context 中的旧 PROJECT_HOME（%s）已失效，请勿再按旧路径操作", sc.Workdir, prevWD)
			}
			if docs := s.getDocSummaries(r.TaskID); len(docs) > 0 {
				resp["docs"] = docs
			}
			if roots, _ := stepTree(s.getSteps(r.TaskID)); len(roots) > 0 {
				if cur := runningStep(roots); cur != nil {
					resp["current_step_id"] = cur.step.StepID
				}
				if r.Steps { // 隐藏参数解锁：默认不给 LLM 完整树
					resp["steps"] = convertNodes(roots, toTaskStepNode)
				}
			}
			return jsonResp(resp), nil
		})
}

// ---- task_update ----

// taskTransitions 任务级状态转移矩阵（done/abandoned 为终态，无出边）。
// onhold 兼作"阻塞、待用户决策"状态，恢复执行走 task_next_step。
var taskTransitions = map[string]map[string]bool{
	StatusPlanning: {StatusOnhold: true, StatusAbandoned: true},
	StatusRunning: {
		StatusOnhold: true, StatusDone: true, StatusAbandoned: true,
	},
	StatusOnhold:    {StatusAbandoned: true},
	StatusDone:      {},
	StatusAbandoned: {},
}

func newTaskUpdate(s *Store, acc TaskAccum) *tool.Tool {
	return tool.New("task_update", "标注任务级状态，或编辑任务字段。转移约束：planning→abandoned；"+
		"running→onhold/done/abandoned；onhold→abandoned；"+
		"done/abandoned 终态不可改。onhold 恢复执行走 task_next_step（非本工具）。"+
		"标记 done 前所有步骤必须已执行（成功/失败/废弃）。字段编辑：title 仅 planning 期可改；"+
		"description/constraints planning/running 期可改（系统任务不可改）；终态全部不可改；auto_advance 改值须有用户明确指令。"+
		"status 与 title/description/constraints/auto_advance 均缺省时报错（无操作）；"+
		"字段编辑可与状态转移组合提交，按转移前状态校验。").
		Params(
			tool.String("task_id").Desc("任务 ID").Required(),
			tool.String("status").Enum(StatusOnhold, StatusDone,
				StatusAbandoned).Desc("目标任务状态（可选；仅做字段编辑时省略）"),
			tool.String("reason").Desc("原因：onhold/abandoned 必填，done 可选"),
			tool.String("title").Desc("新标题（仅 planning 期可改）"),
			tool.String("description").Desc("新描述（planning/running 期可改）"),
			tool.String("constraints").Desc("新约束（planning/running 期可改）"),
			tool.Bool("auto_advance").Desc("推进方式：false=逐步（默认，每步停下等用户），"+
				"true=自动（步骤间不停）；planning/running 期可改，改值须有用户明确指令"),
		).
		Func(func(r struct {
			TaskID      string `json:"task_id"`
			Status      string `json:"status"`
			Reason      string `json:"reason"`
			Title       string `json:"title"`
			Description string `json:"description"`
			Constraints string `json:"constraints"`
			AutoAdvance *bool  `json:"auto_advance"`
		}) ([]openai.ContentPart, error) {
			resp, err := s.taskUpdate(r.TaskID, r.Status, r.Reason,
				r.Title, r.Description, r.Constraints, r.AutoAdvance)
			if err != nil {
				return errResp(err), nil
			}
			// 终态转移：挂起完结段落，由 serve 在本回合结束后落盘成新压缩点。
			// 取标题失败不影响已生效的状态，只是本次不产生压缩点，故不向 LLM 报错。
			if acc != nil && (r.Status == StatusDone || r.Status == StatusAbandoned) {
				if t, err := s.getTask(r.TaskID); err == nil {
					taskSys := fmt.Sprintf("## 任务已完结：%s\n\ntask_id: %s\n终态：%s。该任务已结束，无需再操作。\n",
						t.Title, r.TaskID, r.Status)
					if err := acc.Finalize(taskSys); err != nil {
						return nil, err
					}
				}
			}
			return jsonResp(resp), nil
		}).Serial()
}

func (s *Store) taskUpdate(taskID, status, reason, title, description, constraints string, autoAdvance *bool) (any, error) {
	t, err := s.getTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status == StatusDone || t.Status == StatusAbandoned {
		return nil, fmt.Errorf("任务已终态（%s），不可修改", t.Status)
	}
	// 字段编辑：title 仅 planning；description/constraints planning+running；
	// 系统任务（system=1 或 sched_id 非空）的 description/constraints 由系统侧写入，LLM 不可改
	if t.System || t.SchedID != "" {
		if strings.TrimSpace(description) != "" || strings.TrimSpace(constraints) != "" {
			return nil, errors.New("系统任务（定时任务）的 description/constraints 由系统写入，不可通过 task_update 修改")
		}
	}
	edits := map[string]any{}
	if strings.TrimSpace(title) != "" {
		if t.Status != StatusPlanning {
			return nil, errors.New("title 仅 planning 期可修改")
		}
		edits["title"] = title
	}
	if strings.TrimSpace(description) != "" {
		if t.Status != StatusPlanning && t.Status != StatusRunning {
			return nil, fmt.Errorf("description 在 %s 状态不可修改", t.Status)
		}
		edits["description"] = description
	}
	if strings.TrimSpace(constraints) != "" {
		if t.Status != StatusPlanning && t.Status != StatusRunning {
			return nil, fmt.Errorf("constraints 在 %s 状态不可修改", t.Status)
		}
		edits["constraints"] = constraints
	}
	if autoAdvance != nil {
		if t.Status != StatusPlanning && t.Status != StatusRunning {
			return nil, fmt.Errorf("auto_advance 在 %s 状态不可修改", t.Status)
		}
		edits["auto_advance"] = *autoAdvance
	}
	if status == "" {
		// 纯字段编辑模式
		if len(edits) == 0 {
			return nil, errors.New("无操作：需提供 status 或 title/description/constraints/auto_advance 之一")
		}
		cols, args := "", []any{}
		for col, val := range edits {
			cols += col + "=?, "
			args = append(args, val)
		}
		cols += "updated=?, "
		args = append(args, time.Now().Unix())
		args = append(args, taskID)
		dbop.Exec(s.db, "UPDATE tasks SET "+cols[:len(cols)-2]+" WHERE task_id=?", args...)
		return map[string]any{"ok": true, "task_id": taskID, "updated_fields": edits}, nil
	}
	allowed := taskTransitions[t.Status]
	if !allowed[status] {
		return nil, fmt.Errorf("非法状态转移：%s → %s", t.Status, status)
	}
	// 字段编辑可与状态转移组合：按转移前状态校验后随转移一并写入
	// 状态转移模式（状态机校验维持现状）
	if status == StatusDone {
		// done 前置校验：所有步骤必须 ∈ {成功, 失败, 废弃}
		for _, st := range s.getSteps(taskID) {
			if st.Status == StepPending || st.Status == StepRunning {
				return nil, fmt.Errorf("存在未完成步骤（%s 状态 %s），不能标记 done；"+
					"请先用 task_next_step 记录/推进步骤结果", st.Title, stepStatusName[st.Status])
			}
		}
	} else if strings.TrimSpace(reason) == "" {
		return nil, fmt.Errorf("reason 必填（%s 需说明原因）", status)
	}
	var reasonVal any
	if strings.TrimSpace(reason) != "" {
		reasonVal = reason
	}
	// 组合提交：字段编辑随转移一并写入（单条 UPDATE，天然原子）
	cols, args := "status=?, status_reason=?", []any{status, reasonVal}
	for col, val := range edits {
		cols += ", " + col + "=?"
		args = append(args, val)
	}
	cols += ", updated=?"
	args = append(args, time.Now().Unix())
	args = append(args, taskID)
	dbop.Exec(s.db, "UPDATE tasks SET "+cols+" WHERE task_id=?", args...)
	return map[string]any{"ok": true, "task_id": taskID, "status": status}, nil
}

// ---- task_pin ----

func newTaskPin(s *Store) *tool.Tool {
	return tool.New("task_pin", "订住/取消订住任务（与\"会话置顶\"无关）：订住后列表置顶显示，"+
		"并豁免终态任务的 24h 隐藏与 7d 自动清理；对任意状态（含终态）的任务均可调用。").
		Params(
			tool.String("task_id").Desc("任务 ID").Required(),
			tool.Bool("pinned").Desc("true=订住，false=取消订住").Required(),
		).
		Func(func(r struct {
			TaskID string `json:"task_id"`
			Pinned bool   `json:"pinned"`
		}) ([]openai.ContentPart, error) {
			if err := s.SetPinned(r.TaskID, r.Pinned); err != nil {
				return errResp(err), nil
			}
			return jsonResp(map[string]any{
				"ok": true, "task_id": r.TaskID, "pinned": r.Pinned,
			}), nil
		}).Serial()
}

// ---- task_list ----

// sinceSeconds 把 "24h"/"7d"/"2w" 换算成秒数。
// 用 int64 解析与运算并做值域上限防护：结果超过 maxSinceSeconds（100 年）报错，
// 避免大数乘法溢出后变成负数或回绕，进而影响后续时间窗口比较。
func sinceSeconds(s string) (int64, error) {
	var n int64
	var unit byte
	if _, err := fmt.Sscanf(s, "%d%c", &n, &unit); err != nil || n <= 0 {
		return 0, fmt.Errorf("since 格式非法: %s（应为 24h/7d/2w 形式）", s)
	}
	var unitSecs int64
	switch unit {
	case 'h':
		unitSecs = 3600
	case 'd':
		unitSecs = 24 * 3600
	case 'w':
		unitSecs = 7 * 24 * 3600
	default:
		return 0, fmt.Errorf("since 格式非法: %s（应为 24h/7d/2w 形式）", s)
	}
	const maxSinceSeconds = 100 * 365 * 24 * 3600
	if n > maxSinceSeconds/unitSecs {
		return 0, fmt.Errorf("since 超出范围: %s（上限 100 年）", s)
	}
	return n * unitSecs, nil
}

// newTaskList 任务列表查询：给定项目工作目录，返回该项目近期任务。纯查询，无折叠与状态排序。
func newTaskList(s *Store) *tool.Tool {
	return tool.New("task_list", "列出任务：传 workdir=当前项目的任务清单。").
		Params(
			tool.String("workdir").Desc("项目工作目录（必填）").Required(),
			tool.String("since").Desc("时间窗口，如 24h/7d/30d/2w；默认 7d"),
		).
		Func(func(r struct {
			Workdir string `json:"workdir"`
			Since   string `json:"since"`
		}) ([]openai.ContentPart, error) {
			if r.Workdir == "" {
				return errResp(errors.New("workdir 不能为空")), nil
			}
			since := r.Since
			if since == "" {
				since = "7d"
			}
			secs, err := sinceSeconds(since)
			if err != nil {
				return errResp(err), nil
			}
			syncKey, err := BelongKeyFor(r.Workdir)
			if err != nil {
				return errResp(err), nil
			}
			return jsonResp(map[string]any{"ok": true, "tasks": s.List(syncKey, time.Now().Unix()-secs)}), nil
		}).Serial()
}

// newTaskProjects 各项目任务数统计。syncKey 即任务归属键：git 项目为 host/repo#branch，
// 非 git 项目为工作目录绝对路径。
func newTaskProjects(s *Store) *tool.Tool {
	return tool.New("task_projects", "列出所有项目及其任务总数：每个项目一行，返回项目归属键（sync_key）、工作目录（workdir）与任务数。").
		Func(func(_ struct{}) ([]openai.ContentPart, error) {
			// MAX(created) 使裸列 workdir 取自最近创建的那行，即返回最近一次任务的路径
			rows := dbop.Query(s.db,
				`SELECT sync_key, workdir, COUNT(*) AS task_count, MAX(created) FROM tasks
					WHERE sync_key <> '' GROUP BY sync_key ORDER BY sync_key`) // sync_key 为空的定时任务不绑定项目，不计入任何项目分组
			var projects []map[string]any
			dbop.FetchRow(rows, func(r dbop.Record) bool {
				projects = append(projects, map[string]any{
					"sync_key":   r["sync_key"],
					"workdir":    r["workdir"],
					"task_count": r["task_count"],
				})
				return true
			})
			return jsonResp(map[string]any{"ok": true, "projects": projects}), nil
		}).Serial()
}

// ---- task_doc ----

// docMaxBytes 附加文档正文大小上限（64KB）。
const docMaxBytes = 64 * 1024

// newTaskDoc 写入（新建或整体覆盖）任务附加文档；读回正文走 task_get（带 doc_id）。
func newTaskDoc(s *Store) *tool.Tool {
	return tool.New("task_doc", "写入（新建或整体覆盖）任务附加文档。语义为全量覆盖，不做追加；"+"读回正文用 task_get 带 doc_id 参数。").Params(
		tool.String("task_id").Desc("任务 ID").Required(),
		tool.String("doc_id").Desc("文档 ID（省略=新建；提供=整体覆盖该篇，可同时改 title）"),
		tool.String("title").Desc("标题（新建必填；覆盖时提供则同步更新）"),
		tool.String("content").Desc("markdown 正文，全量覆盖（上限 64KB）").Required(),
	).
		Func(func(r struct {
			TaskID  string `json:"task_id"`
			DocID   string `json:"doc_id"`
			Title   string `json:"title"`
			Content string `json:"content"`
		}) ([]openai.ContentPart, error) {
			resp, err := s.taskDocWrite(r.TaskID, r.DocID, r.Title, r.Content)
			if err != nil {
				return errResp(err), nil
			}
			return jsonResp(resp), nil
		}).Serial()
}

// taskDocWrite task_doc 工具实现：省略 doc_id 新建，提供则整体覆盖。
func (s *Store) taskDocWrite(taskID, docID, title, content string) (any, error) {
	t, err := s.getTask(taskID)
	if err != nil {
		return nil, err
	}
	if t.Status == StatusDone || t.Status == StatusAbandoned {
		return nil, fmt.Errorf("任务已终态（%s），禁止写入附加文档", t.Status)
	}
	if len(content) > docMaxBytes {
		return nil, fmt.Errorf("content 超过上限（%d 字节，实际 %d）", docMaxBytes, len(content))
	}
	if docID == "" {
		// 新建
		if strings.TrimSpace(title) == "" {
			return nil, errors.New("新建时 title 必填")
		}
		docID = newID("doc-")
		dbop.Exec(s.db, `INSERT INTO task_docs (doc_id, task_id, title, content) VALUES (?, ?, ?, ?)`,
			docID, taskID, title, content)
		return map[string]any{"ok": true, "task_id": taskID, "doc_id": docID, "created": true}, nil
	}
	// 覆盖：文档必须属于该任务
	var owner string
	rec := dbop.QueryRow(s.db, `SELECT task_id FROM task_docs WHERE doc_id=?`, docID)
	if rec["task_id"] == nil {
		return nil, fmt.Errorf("doc not found: %s", docID)
	}
	owner = rec.Str("task_id")
	if owner != taskID {
		return nil, errors.New("doc_id 不属于该任务")
	}
	if strings.TrimSpace(title) != "" {
		dbop.Exec(s.db, `UPDATE task_docs SET title=?, content=?, updated=? WHERE doc_id=?`, title, content, time.Now().Unix(), docID)
	} else {
		dbop.Exec(s.db, `UPDATE task_docs SET content=?, updated=? WHERE doc_id=?`, content, time.Now().Unix(), docID)
	}
	return map[string]any{"ok": true, "task_id": taskID, "doc_id": docID, "created": false}, nil
}

// stepCount 任务步骤总数（用于判定「计划已写好、待用户批准执行」）。
func (s *Store) stepCount(taskID string) int64 {
	return dbop.QueryRow(s.db, `SELECT COUNT(*) AS n FROM task_steps WHERE task_id=?`, taskID).Int("n")
}
