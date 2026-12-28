package serve

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io"
	"path"
	"strings"

	"go.xrfang.cn/dbop/v2"
)

// importSizeLimit 导入 zip 体积上限（50MB），与导出软上限同值。
const importSizeLimit = 50 << 20

// importEntry 是导入预览清单中的单个条目。
type importEntry struct {
	Name            string `json:"name"`
	Title           string `json:"title,omitempty"`
	Type            string `json:"type"`   // pref | skill | unknown
	Target          string `json:"target"` // global | personal
	Status          string `json:"status"` // new | conflict | permission-denied | invalid
	Reason          string `json:"reason,omitempty"`
	ConflictTitle   string `json:"conflictTitle,omitempty"`
	ConflictUpdated int64  `json:"conflictUpdated,omitempty"`
	top             string // zip 内顶层目录名（内部定位用，不序列化）
}

// importFile 是 skill 条目内的单个文件（rel 为相对条目目录的斜杠路径）。
type importFile struct {
	rel string
	f   *zip.File
}

// importPayload 是单个条目的可执行载荷：pref 为正文，skill 为目录内全部文件。
type importPayload struct {
	prefBody string       // pref：frontmatter 之后的正文（savePref 的 body 参数）
	files    []importFile // skill：条目目录内全部文件（含 SKILL.md 与附件，含二进制）
}

// isHiddenPath 判断 zip 内路径是否含隐藏段（任一路径段以 . 开头，含 .DS_Store 等）。
// 注意：".." 段不以隐藏文件处理（否则会被静默忽略），交由 zip-slip 防护显式报错。
func isHiddenPath(p string) bool {
	for seg := range strings.SplitSeq(p, "/") {
		if seg != "" && seg != ".." && strings.HasPrefix(seg, ".") {
			return true
		}
	}
	return false
}

// readZipEntry 读取单个 zip 条目内容（上限 50MB，防解压炸弹放大）。
func readZipEntry(f *zip.File) ([]byte, error) {
	if f.UncompressedSize64 > importSizeLimit {
		return nil, fmt.Errorf("zip 条目 %s 解压后超过 50MB 上限", f.Name)
	}
	rc, err := f.Open()
	if err != nil {
		return nil, fmt.Errorf("打开 zip 条目 %s 失败: %w", f.Name, err)
	}
	defer rc.Close()
	data, err := io.ReadAll(io.LimitReader(rc, importSizeLimit+1))
	if err != nil {
		return nil, fmt.Errorf("读取 zip 条目 %s 失败: %w", f.Name, err)
	}
	if int64(len(data)) > importSizeLimit {
		return nil, fmt.Errorf("zip 条目 %s 解压后超过 50MB 上限", f.Name)
	}
	return data, nil
}

// parseImportZip 解析导入 zip：文件树即权威，zip 只是容器，无 manifest。
// 单层解包：顶层若恰好只有一个目录且无顶层散文件，则视为打包时多包了一层
// 包装目录，剥去该层前缀（最多一次）；但若该目录根部直接含 PREF.md/SKILL.md
// （本身就是单条目），则不剥离。隐藏文件/目录（任一路径段以 . 开头）一律忽略。
// 按顶层目录名分组为候选条目，
// 每条目判型（含 PREF.md→pref、含 SKILL.md→skill、两者都有或都没有→invalid），
// 不递归扫描条目内子目录中的 PREF.md/SKILL.md。
// login 为当前用户 login（pref 落点经 prefScope 归一化）；admin 决定 skill 是否可落 global。
// 同时返回各条目的执行载荷（键为条目名 e.Name；invalid 条目无载荷）。
func parseImportZip(data []byte, login string, admin bool) ([]importEntry, map[string]*importPayload, error) {
	if int64(len(data)) > importSizeLimit {
		return nil, nil, fmt.Errorf("zip 体积超过 50MB 上限")
	}
	zr, err := zip.NewReader(bytes.NewReader(data), int64(len(data)))
	if err != nil {
		return nil, nil, fmt.Errorf("不是合法的 zip 文件: %w", err)
	}
	// 收集非隐藏的文件条目（目录条目跳过）
	type item struct {
		path string
		file *zip.File
	}
	items := []item{}
	topDirs := map[string]bool{}
	topFiles := map[string]bool{}
	for _, f := range zr.File {
		name := strings.TrimSuffix(f.Name, "/")
		if name == "" || isHiddenPath(name) {
			continue
		}
		if strings.HasSuffix(f.Name, "/") {
			topDirs[path.Base(name)] = true // 仅用于单层解包判定
			continue
		}
		items = append(items, item{path: name, file: f})
		if strings.Contains(name, "/") {
			// 从文件路径推断顶层目录（zip 可能不含显式目录条目）
			top, _, _ := strings.Cut(name, "/")
			topDirs[top] = true
		} else {
			topFiles[name] = true
		}
	}
	// 单层解包判定：顶层恰好只有一个目录且无顶层散文件
	if len(topDirs) == 1 && len(topFiles) == 0 {
		prefix := ""
		for d := range topDirs {
			prefix = d + "/"
		}
		// 该目录根部直接含 PREF.md/SKILL.md 时它本身就是单条目，不剥离
		isEntry := false
		for _, it := range items {
			if it.path == prefix+"PREF.md" || it.path == prefix+"SKILL.md" {
				isEntry = true
				break
			}
		}
		if !isEntry {
			for i := range items {
				items[i].path = strings.TrimPrefix(items[i].path, prefix)
			}
		}
	}
	// 按顶层目录名分组
	type group struct {
		prefMD  *zip.File
		skillMD *zip.File
		files   []importFile // 条目目录内全部文件（含 PREF.md/SKILL.md）
		bad     bool         // 任一文件路径含 ".." 段（zip-slip 防护）
	}
	groups := map[string]*group{}
	order := []string{}
	for _, it := range items {
		top, rest, hasSlash := strings.Cut(it.path, "/")
		if !hasSlash || rest == "" {
			// 顶层散文件：不在任何条目目录内，按 invalid 条目报告（错误禁止静默）
			if _, ok := groups[top]; !ok {
				groups[top] = &group{}
				order = append(order, top)
			}
			continue
		}
		g, ok := groups[top]
		if !ok {
			g = &group{}
			groups[top] = g
			order = append(order, top)
		}
		for seg := range strings.SplitSeq(rest, "/") {
			if seg == ".." {
				g.bad = true
			}
		}
		g.files = append(g.files, importFile{rel: rest, f: it.file})
		switch rest {
		case "PREF.md":
			g.prefMD = it.file
		case "SKILL.md":
			g.skillMD = it.file
		}
	}
	// 逐条目判型与权限/冲突标记
	entries := []importEntry{}
	payloads := map[string]*importPayload{}
	for _, top := range order {
		g := groups[top]
		e := importEntry{Name: top, Target: "personal", top: top}
		switch {
		case g.bad:
			e.Type = "unknown"
			e.Status = "invalid"
			e.Reason = "条目内存在路径含 .. 的文件，拒绝导入"
		case g.prefMD != nil && g.skillMD != nil:
			e.Type = "unknown"
			e.Status = "invalid"
			e.Reason = "同时包含 PREF.md 与 SKILL.md，无法判型"
		case g.prefMD == nil && g.skillMD == nil:
			e.Type = "unknown"
			e.Status = "invalid"
			e.Reason = "未找到 PREF.md/SKILL.md"
		case g.prefMD != nil:
			e.Type = "pref"
			if prefScope(login) == "" { // admin 即全局：admin 导入 pref 落全局行
				e.Target = "global"
			} else {
				e.Target = "personal"
			}
			data, err := readZipEntry(g.prefMD)
			if err != nil {
				e.Status = "invalid"
				e.Reason = err.Error()
				break
			}
			fm, body := splitPrefMD(string(data))
			name, err := checkEntryName(fm.Name)
			if err != nil || fm.Title == "" {
				e.Status = "invalid"
				e.Reason = "PREF.md frontmatter 缺 name 或 title"
				break
			}
			e.Name = name
			e.Title = fm.Title
			payloads[name] = &importPayload{prefBody: body}
			// 冲突：目标分区已有同名非墓碑行
			if row := getPrefRaw(prefScope(login), name); row != nil && row.Title != "" {
				e.Status = "conflict"
				e.ConflictTitle = row.Title
				e.ConflictUpdated = row.Updated
			} else {
				e.Status = "new"
			}
		default: // skill
			e.Type = "skill"
			e.Target = "global"
			if !admin {
				e.Status = "permission-denied"
				e.Reason = "全局 skill 仅管理员可导入"
				break
			}
			data, err := readZipEntry(g.skillMD)
			if err != nil {
				e.Status = "invalid"
				e.Reason = err.Error()
				break
			}
			fm, _ := splitSkillMD(string(data))
			name, err := checkEntryName(fm.Name)
			if err != nil {
				e.Status = "invalid"
				e.Reason = "SKILL.md frontmatter 缺 name"
				break
			}
			e.Name = name
			e.Title = fm.Description
			payloads[name] = &importPayload{files: g.files}
			// 冲突：全局 skill 表已有同名行
			if r := dbop.QueryRow(cf.DB(), `SELECT description FROM skill WHERE scope = '' AND name = ?`, name); r != nil {
				e.Status = "conflict"
				e.ConflictTitle = r.Str("description")
			} else {
				e.Status = "new"
			}
		}
		entries = append(entries, e)
	}
	return entries, payloads, nil
}
