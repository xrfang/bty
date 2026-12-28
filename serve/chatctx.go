package serve

import (
	"fmt"
	"os"
	"os/user"
	"path/filepath"
	"slices"
	"sort"
	"strings"
)

// chatCtx是为了保存会动态注入到用户信息中的环境变量设计的
type chatCtx struct {
	auth string //授权信息
	tree string //目录树
}

// Build 构建动态上下文，如果新计算出来的上下文和前次计算的结果一致，就返回空，否则，
// 返回新的上下文。参数 hist 是聊天记录所在的目录，paths是授权路径信息。
func (cc chatCtx) Build(hist string, paths sessionPaths) (ctx string, errs []error) {
	cc.auth = ""
	cc.tree = ""
	pathCtx := filepath.Join(hist, "path.ctx")
	oldAuth, _ := os.ReadFile(pathCtx)
	if newAtuh := cc.landlockInfo(paths); string(oldAuth) != newAtuh {
		cc.auth = newAtuh
		if err := os.WriteFile(pathCtx, []byte(newAtuh), 0644); err != nil {
			errs = append(errs, fmt.Errorf("chatCtx.Build: persist landlockInfo failed (%v)", err))
		}
	}
	treeCtx := filepath.Join(hist, "tree.ctx")
	oldTree, _ := os.ReadFile(treeCtx)
	if newTree := cc.projectTree(paths.Home); string(oldTree) != newTree {
		cc.tree = newTree
		if err := os.WriteFile(treeCtx, []byte(newTree), 0644); err != nil {
			errs = append(errs, fmt.Errorf("chatCtx.Build: persist projectTree failed (%v)", err))
		}
	}
	return cc.build(), errs
}

func (cc chatCtx) build() string {
	var sb strings.Builder
	if cc.auth != "" {
		sb.WriteString(cc.auth)
	}
	if cc.tree != "" {
		sb.WriteString(cc.tree)
	}
	if sb.Len() == 0 {
		return ""
	}
	return "<system-context>" + sb.String() + "</system-context>"
}

// stripSystemContext 剥离 <system-context>...</system-context> 标签及其内容。
// 该标签仅供 LLM，不应出现在前端 UI（消息气泡、导航 snippet 等）。
func stripSystemContext(s string) string {
	const open = "<system-context>"
	const close = "</system-context>"
	i := strings.Index(s, open)
	if i < 0 {
		return s
	}
	end := strings.Index(s[i+len(open):], close)
	if end < 0 {
		return s
	}
	return strings.TrimSpace(s[:i] + s[i+len(open)+end+len(close):])
}

func (cc chatCtx) landlockInfo(paths sessionPaths) string {
	var sb strings.Builder
	sb.WriteString("# 当前你可访问的路径：\n\n")
	sb.WriteString("可读写：\n")
	sb.WriteString("    ")
	sb.WriteString(paths.Home)
	sb.WriteString("   项目（当前会话）目录\n")
	sb.WriteString("    ")
	sb.WriteString(paths.Sandbox)
	sb.WriteString("   用户在对话中说的 /root\n")
	for _, p := range stableByInode(paths.RW, paths.Home, paths.Sandbox) {
		sb.WriteString("    " + p + "   可写授权目录\n")
	}
	if ro := stableByInode(paths.RO); len(ro) > 0 {
		sb.WriteString("\n只读：\n")
		roLines := make([]string, len(ro))
		for i, p := range ro {
			roLines[i] = "    " + p
		}
		sb.WriteString(strings.Join(roLines, "\n"))
		sb.WriteString("\n")
	}
	sb.WriteString("\n每次使用沙箱的pwd都是 ")
	sb.WriteString(paths.Home)
	sb.WriteString("，在沙箱中执行 cd 仅在当前命令有效。\n")
	if u, err := user.Current(); err == nil {
		sb.WriteString("\nBTY_PROCESS_USER = ")
		sb.WriteString(u.Username)
		sb.WriteString("（bty 进程运行的操作系统用户）\n")
		sb.WriteString("当用户打开沙箱锁时，可执行 ssh ")
		sb.WriteString(u.Username)
		sb.WriteString("@localhost 运行用户允许的操作。\n")
	}
	return sb.String()
}

// stableByInode 按 inode 变更时间升序排序（新增条目追加到末尾，保持 prompt 前缀稳定），
// 跳过 skip 中的条目（已单列的项）。
func stableByInode(paths []string, skip ...string) []string {
	out := make([]string, 0, len(paths))
	for _, p := range paths {
		if slices.Contains(skip, p) {
			continue
		}
		out = append(out, p)
	}
	slices.SortStableFunc(out, func(a, b string) int {
		ta, tb := inodeTime(a), inodeTime(b)
		if c := ta.Compare(tb); c != 0 {
			return c
		}
		// 时间相同（含零值）回退名字序保证确定性
		return strings.Compare(a, b)
	})
	return out
}

// snapshotNodeBudget 单次扫描最多访问的目录数。超出会被截断。
const snapshotNodeBudget = 1000

// readOneDir 读取 absRoot 下相对路径 rel 对应的目录，按字典序返回过滤后的子目录条目（不带 Subdirs）。
func readOneDir(absRoot, rel string) dirInfo {
	full := filepath.Join(absRoot, rel)
	info := dirInfo{Path: rel}
	entries, err := os.ReadDir(full)
	if err != nil {
		return info
	}
	for _, e := range entries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || atlasIgnoreNames[name] {
			continue
		}
		if !e.IsDir() || atlasIgnoreDirs[name] {
			continue
		}
		info.Subdirs = append(info.Subdirs, dirInfo{Path: filepath.Join(rel, name)})
	}
	sort.Slice(info.Subdirs, func(i, j int) bool {
		return info.Subdirs[i].Path < info.Subdirs[j].Path
	})
	return info
}

// scanSnapshot 以 BFS 方式扫描 absRoot，访问目录数 ≤ snapshotNodeBudget。返回根节点与是否截断。
func scanSnapshot(absRoot string) (dirInfo, bool) {
	root := readOneDir(absRoot, "")
	truncated := false
	count := 1 // 根目录已计入

	queue := []*dirInfo{&root}
	for len(queue) > 0 {
		cur := queue[0]
		queue = queue[1:]

		stubs := cur.Subdirs
		expanded := make([]dirInfo, 0, len(stubs))
		for _, stub := range stubs {
			if count >= snapshotNodeBudget {
				truncated = true
				cur.Subdirs = expanded
				// 清空队列中未访问节点的残留 stubs，避免树节点数超 K
				for _, q := range queue {
					q.Subdirs = nil
				}
				return root, truncated
			}
			expanded = append(expanded, readOneDir(absRoot, stub.Path))
			count++
		}
		cur.Subdirs = expanded
		for i := range expanded {
			queue = append(queue, &cur.Subdirs[i])
		}
	}
	return root, truncated
}

func (cc chatCtx) projectTree(home string) string {
	if home == "" {
		return ""
	}
	info, truncated := scanSnapshot(home)
	var sb strings.Builder
	sb.WriteString("\n当前项目的目录结构如下")
	if truncated {
		sb.WriteString("（目录数量超过1000，部分深层目录未列出）")
	}
	sb.WriteString("：\n\nPROJECT_HOME = ")
	sb.WriteString(home)
	sb.WriteString("\n\n")
	sb.WriteString(renderDirBlock(info, 0))
	return sb.String()
}
