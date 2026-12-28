package serve

import (
	"strings"
	"testing"
)

// TestCheckEntryName checkEntryName 边界用例：长度上下限、首末字符、
// 连续连字符、字符集、trim 行为。
func TestCheckEntryName(t *testing.T) {
	sixtyFour := "a" + strings.Repeat("b", 62) + "9" // 恰好 64 字符
	valid := []string{
		"abc",             // 最短 3
		"ab1",             // 3 字符含数字
		"a-b",             // 连字符在中间
		"foo-bar-baz",     // 多段
		sixtyFour,         // 恰好 64 字符
		"  spaced-name  ", // trim 后合法
	}
	for _, n := range valid {
		got, err := checkEntryName(n)
		if err != nil {
			t.Errorf("应合法 %q: %v", n, err)
			continue
		}
		if want := strings.TrimSpace(n); got != want {
			t.Errorf("应 trim: %q -> %q, got %q", n, want, got)
		}
	}

	invalid := map[string]string{
		"":                                  "空",
		"   ":                               "纯空白",
		"ab":                                "2 字符（低于下限）",
		"Abc":                               "大写开头",
		"aBc":                               "含大写",
		"1abc":                              "数字开头",
		"-abc":                              "连字符开头",
		"abc-":                              "连字符结尾",
		"a--b":                              "连续连字符",
		"中文名":                               "中文",
		"a b":                               "含空格",
		"a_b":                               "下划线",
		"a" + strings.Repeat("b", 63) + "9": "65 字符（超上限）",
	}
	for n, why := range invalid {
		if _, err := checkEntryName(n); err == nil {
			t.Errorf("应拒绝 %q（%s）", n, why)
		}
	}
}
