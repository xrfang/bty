package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"syscall"
	"time"
)

// inodeTime 取文件的 inode 变更时间（Ctim）。索引按它排序而非文件名：
// 新增条目只会追加到列表尾部，保持 system prompt 前缀稳定以命中 kvcache。
// Stat 失败或类型断言失败返回零值，调用方将其排在末尾。
func inodeTime(path string) time.Time {
	fi, err := os.Stat(path)
	if err != nil {
		return time.Time{}
	}
	if st, ok := fi.Sys().(*syscall.Stat_t); ok {
		return time.Unix(st.Ctim.Sec, st.Ctim.Nsec)
	}
	return fi.ModTime()
}

// summarizeAtlas 扫描 home/.botany/*.md（扁平，不再有 atlas 子目录），
// 读取每个文件的 h1 标题，按 inode 变更时间升序输出扁平列表。
// 约定是"每一个主题一个文件"；子目录（如 skills/）与非 .md 文件跳过。
// 目录不存在/为空/无有效条目时整段不输出。
func summarizeAtlas(sb *strings.Builder, home string) {
	botanyDir := filepath.Join(home, ".botany")
	entries, err := os.ReadDir(botanyDir)
	if err != nil || len(entries) == 0 {
		return
	}
	type item struct {
		name, title string
		mod         time.Time
	}
	var items []item
	for _, e := range entries {
		if e.IsDir() || !strings.HasSuffix(e.Name(), ".md") {
			continue
		}
		p := filepath.Join(botanyDir, e.Name())
		title := extractH1(p)
		if title == "" {
			continue
		}
		items = append(items, item{e.Name(), title, inodeTime(p)})
	}
	if len(items) == 0 {
		return
	}
	sort.Slice(items, func(i, j int) bool {
		if !items[i].mod.Equal(items[j].mod) {
			return items[i].mod.Before(items[j].mod)
		}
		return items[i].name < items[j].name
	})
	sb.WriteString("\n### .botany 目录下的笔记\n\n")
	for _, it := range items {
		fmt.Fprintf(sb, "- %s: %s\n", it.name, it.title)
	}
}
