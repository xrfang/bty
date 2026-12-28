package serve

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/openai"
)

func TestStripImageFromHistory(t *testing.T) {
	textPart := openai.ContentPart{Type: "text", Text: "看这张图"}
	imgPart := openai.ContentPart{Type: "image_url"}
	msgs := []openai.Message{
		openai.UserText("你好"),
		{Role: "user", Content: []openai.ContentPart{textPart, imgPart}},
		{Role: "user", Content: []openai.ContentPart{imgPart}},
		{Role: "assistant", Content: nil},
	}
	out, err := stripImageFromHistory(msgs)
	if err != nil {
		t.Fatal(err)
	}
	if len(out) != 3 {
		t.Fatalf("期望 3 条消息（纯图片消息应被丢弃），实际 %d", len(out))
	}
	if len(out[1].Content) != 1 || out[1].Content[0].Type != "text" {
		t.Fatalf("图文混合消息应保留文本 part，实际 %+v", out[1].Content)
	}
}

// TestMigrateStaticPrompt 验证旧格式 prompt.ctx 迁移：内嵌的
// "## 可用 skill / pref 清单" 段被剔除并重写，静态段（MaxTokens 等）保留；
// 新格式文件原样返回且不被改写。
func TestMigrateStaticPrompt(t *testing.T) {
	tmp := t.TempDir()
	path := filepath.Join(tmp, "prompt.ctx")

	old := "静态段开头\n\n# 重要提示\n\n- MaxTokens 4096\n\n## 可用 skill / pref 清单\n\n- stale-skill: 过期条目\n- stale-pref\n\n# 重要提示\n\n- 尾部\n"
	if err := os.WriteFile(path, []byte(old), 0644); err != nil {
		t.Fatal(err)
	}
	got := migrateStaticPrompt(path, old)
	want := "静态段开头\n\n# 重要提示\n\n- MaxTokens 4096\n"
	if got != want {
		t.Fatalf("旧格式清理结果不符:\n got=%q\nwant=%q", got, want)
	}
	data, _ := os.ReadFile(path)
	if string(data) != want {
		t.Fatalf("文件未重写为清理后内容: %q", string(data))
	}

	// 新格式：不含清单段，原样返回且内容不变
	fresh := "新格式静态内容\n# 重要提示\n"
	if err := os.WriteFile(path, []byte(fresh), 0644); err != nil {
		t.Fatal(err)
	}
	if got := migrateStaticPrompt(path, fresh); got != fresh {
		t.Fatalf("新格式应原样返回, got %q", got)
	}
	data, _ = os.ReadFile(path)
	if string(data) != fresh {
		t.Fatalf("新格式文件不应被改写: %q", string(data))
	}
}

// TestRenderSkillPrefListNameTiebreak 验证同 kind 组内按 name 升序排列，
// updated 变化不影响顺序（顺序确定性）。
func TestRenderSkillPrefListNameTiebreak(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(12999, tmp)
	register()
	for _, n := range []string{"zzz", "aaa", "mmm"} {
		savePref("alice", n, "标题", "body")
		dbop.Exec(cf.DB(), `UPDATE pref SET rank=7 WHERE login='alice' AND name=?`, n)
	}
	s := renderSkillPrefList("alice", tmp)
	pos := func(list, item string) int { return strings.Index(list, "- "+item) }
	if pos(s, "aaa") < 0 || pos(s, "mmm") < 0 || pos(s, "zzz") < 0 || !(pos(s, "aaa") < pos(s, "mmm") && pos(s, "mmm") < pos(s, "zzz")) {
		t.Fatalf("同 rank 应按 name 升序排列:\n%s", s)
	}
	// 更新其中一条（updated 变化、rank 不变），相对顺序不应改变
	savePref("alice", "aaa", "标题改", "body2")
	dbop.Exec(cf.DB(), `UPDATE pref SET rank=7 WHERE login='alice' AND name='aaa'`)
	s2 := renderSkillPrefList("alice", tmp)
	if pos(s2, "aaa") < 0 || pos(s2, "mmm") < 0 || pos(s2, "zzz") < 0 || !(pos(s2, "aaa") < pos(s2, "mmm") && pos(s2, "mmm") < pos(s2, "zzz")) {
		t.Fatalf("updated 变化不应重排:\n%s", s2)
	}
}

// TestRenderSkillPrefListOrder 验证渲染顺序由 kind+name 决定：skill 组整体在
// pref 组之前、组内 name 升序；rank 变化只影响超限截断取舍，不改变渲染顺序。
func TestRenderSkillPrefListOrder(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(13000, tmp)
	register()
	for _, it := range []struct {
		name string
		rank int
	}{{"bbb", 1}, {"aaa", 2}, {"ccc", 3}} {
		savePref("alice", it.name, "标题", "body")
		dbop.Exec(cf.DB(), `UPDATE pref SET rank=? WHERE login='alice' AND name=?`, it.rank, it.name)
	}
	dir := filepath.Join(tmp, ".botany", "skills", "zzz")
	os.MkdirAll(dir, 0755)
	os.WriteFile(filepath.Join(dir, "SKILL.md"), []byte("---\nname: zzz\ndescription: 项目技能\n---\n正文"), 0644)
	rebuildSkillIndex(tmp)

	pos := func(list, item string) int { return strings.Index(list, "- "+item) }
	s := renderSkillPrefList("alice", tmp)
	if !(pos(s, "zzz") >= 0 && pos(s, "zzz") < pos(s, "aaa") && pos(s, "aaa") < pos(s, "bbb") && pos(s, "bbb") < pos(s, "ccc")) {
		t.Fatalf("应按 skill 组先于 pref 组、组内 name 升序排列:\n%s", s)
	}
	// 反转 pref 的 rank：渲染顺序不应改变
	dbop.Exec(cf.DB(), `UPDATE pref SET rank=10 WHERE login='alice' AND name='aaa'`)
	dbop.Exec(cf.DB(), `UPDATE pref SET rank=20 WHERE login='alice' AND name='bbb'`)
	s2 := renderSkillPrefList("alice", tmp)
	if !(pos(s2, "zzz") < pos(s2, "aaa") && pos(s2, "aaa") < pos(s2, "bbb") && pos(s2, "bbb") < pos(s2, "ccc")) {
		t.Fatalf("rank 变化不应重排:\n%s", s2)
	}
}

// TestRenderSkillPrefListTruncateByRank 验证超限截断仍按 rank 取舍（而非 name），
// 截断后的渲染顺序仍按 name 升序。
func TestRenderSkillPrefListTruncateByRank(t *testing.T) {
	tmp := t.TempDir()
	loadConfig(13001, tmp)
	register()
	for i := 1; i <= 55; i++ {
		n := fmt.Sprintf("p%02d", i)
		savePref("alice", n, "标题", "body")
		dbop.Exec(cf.DB(), `UPDATE pref SET rank=? WHERE login='alice' AND name=?`, 56-i, n)
	}
	s := renderSkillPrefList("alice", tmp)
	pos := func(item string) int { return strings.Index(s, "- "+item) }
	for i := 1; i <= 5; i++ {
		if pos(fmt.Sprintf("p%02d", i)) >= 0 {
			t.Fatalf("p%02d rank 最高应被截掉:\n%s", i, s)
		}
	}
	if !(pos("p06") >= 0 && pos("p55") >= 0 && pos("p06") < pos("p55")) {
		t.Fatalf("截断集合或渲染顺序错误:\n%s", s)
	}
}
