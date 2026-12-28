package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

const (
	atlasMaxDepth = 9 // 目录递归深度硬上限（从根算起）
	atlasMaxChild = 9 // 子目录数上限：超过则不 drilldown（仅报告计数）
)

type (
	// dirInfo 描述扫描结果中的一个目录。
	// 子目录数超过上限时 Subdirs 为空（目录被折叠）。
	dirInfo struct {
		Path    string    // 相对 root 的路径；根目录为 ""
		Subdirs []dirInfo // 展开的子目录
	}
)

var (
	// atlasIgnoreDirs 普适噪音：跨场景都需要过滤的目录。
	atlasIgnoreDirs = map[string]bool{
		".git":         true,
		"node_modules": true,
	}
	// atlasIgnoreNames 普适噪音文件名（隐藏文件之外）。
	atlasIgnoreNames = map[string]bool{
		".DS_Store": true,
		"Thumbs.db": true,
	}
)

// resolveAtlasRoot 解析 subdir 并校验落在 home 内；返回绝对路径。
func resolveAtlasRoot(home, subdir string) (string, error) {
	subdir = strings.TrimSpace(subdir)
	root := filepath.Clean(filepath.Join(home, subdir))
	homeClean := filepath.Clean(home) + string(filepath.Separator)
	if root != filepath.Clean(home) && !strings.HasPrefix(root+string(filepath.Separator), homeClean) {
		return "", fmt.Errorf("subdir %q 解析后 %q 超出工作目录 %q", subdir, root, home)
	}
	return root, nil
}

// scanProject 递归扫描 root，返回完整目录树。
// drilldown：可选，要强制展开的目录路径列表（相对 root）。不支持通配，必须指定具体路径。
func scanProject(root string, drilldown []string) dirInfo {
	dset := make(map[string]bool, len(drilldown))
	for _, d := range drilldown {
		dset[d] = true
	}
	return scanDir(root, "", dset, 0)
}

// scanDir 扫描单个目录。
func scanDir(absRoot, rel string, dset map[string]bool, depth int) dirInfo {
	full := filepath.Join(absRoot, rel)
	dirEntries, err := os.ReadDir(full)
	if err != nil {
		return dirInfo{Path: rel}
	}

	var subdirs []os.DirEntry
	for _, e := range dirEntries {
		name := e.Name()
		if strings.HasPrefix(name, ".") || atlasIgnoreNames[name] {
			continue
		}
		if e.IsDir() {
			if atlasIgnoreDirs[name] {
				continue
			}
			subdirs = append(subdirs, e)
		}
	}

	info := dirInfo{Path: rel}

	// 决定是否展开：
	//   - 深度 ≥ atlasMaxDepth -> 不展开（硬上限）
	//   - 子目录数 > atlasChildThreshold -> 不展开（仅报告计数）
	//   - 其余 -> 展开
	//   - drilldown 命中可强制展开（即使超过子目录数限制）
	expanded := false
	switch {
	case depth >= atlasMaxDepth:
		expanded = false
	case len(subdirs) > atlasMaxChild:
		// drilldown 命中可强制展开
		for d := range dset {
			if d == rel || strings.HasPrefix(d, rel+string(filepath.Separator)) {
				expanded = true
				break
			}
		}
	default:
		expanded = true
	}

	if expanded {
		// 子目录按名称排序，保证输出顺序稳定（不随 mtime 变化）
		sort.Slice(subdirs, func(i, j int) bool {
			return subdirs[i].Name() < subdirs[j].Name()
		})
		for _, e := range subdirs {
			childRel := filepath.Join(rel, e.Name())
			info.Subdirs = append(info.Subdirs, scanDir(absRoot, childRel, dset, depth+1))
		}
	}

	return info
}
func renderDirBlock(d dirInfo, depth int) string {
	var sb strings.Builder
	name := filepath.Base(d.Path)
	if name == "" || name == "." || name == string(filepath.Separator) {
		name = "/"
	} else {
		name = name + "/"
	}
	indent := strings.Repeat("  ", depth)
	if depth > 0 {
		sb.WriteString(indent)
		sb.WriteString("- ")
		sb.WriteString(name)
		sb.WriteString("\n")
	}
	for _, sd := range d.Subdirs {
		sb.WriteString(renderDirBlock(sd, depth+1))
	}
	return sb.String()
}

// extractH1 读取 path 文件，返回首个非空行中 "# xxx" 形式的 h1 标题。
// 文件缺失、空文件、或首个非空行不以 "# " 开头时返回空串。
func extractH1(path string) string {
	data, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	for line := range strings.SplitSeq(string(data), "\n") {
		line = strings.TrimSpace(line)
		if line == "" {
			continue
		}
		if strings.HasPrefix(line, "# ") {
			return strings.TrimSpace(line[2:])
		}
		return ""
	}
	return ""
}

func summarizeProject(home string) string {
	var sb strings.Builder
	sb.WriteString("## 记忆索引\n")
	summarizeAtlas(&sb, home)
	return sb.String()
}
