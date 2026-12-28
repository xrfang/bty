package serve

import (
	"reflect"
	"testing"
)

// TestParseMultilineLines 覆盖解析器的全部公开行为分支。
// 注释规则：# 出现在行首或仅前导空白之后视为注释；其他位置的 # 一律保留为值。
func TestParseMultilineLines(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want []string
	}{
		{
			name: "空字符串返回nil",
			in:   "",
			want: nil,
		},
		{
			name: "纯空行返回nil",
			in:   "\n\n\n",
			want: nil,
		},
		{
			name: "纯空白行返回nil",
			in:   "   \n\t\n  \t  \n",
			want: nil,
		},
		{
			name: "纯注释返回nil",
			in:   "# 顶层注释\n# 另一条注释\n",
			want: nil,
		},
		{
			name: "前导空白后#仍视作注释",
			in:   "   # 缩进注释\n\t# tab后注释\n",
			want: nil,
		},
		{
			name: "混合内容：值+空行+注释+值",
			in:   "/path/one\n\n# 这是注释\n/path/two\n",
			want: []string{"/path/one", "/path/two"},
		},
		{
			name: "行中任意位置#当作值",
			in:   "path#frag\nfoo#bar",
			want: []string{"path#frag", "foo#bar"},
		},
		{
			name: "行尾#保留为值",
			in:   "foo #bar\nbaz#",
			want: []string{"foo #bar", "baz#"},
		},
		{
			name: "首字符非#但后续#保留",
			in:   "/data/with#anchor\n# 真的注释\n/etc/conf#local",
			want: []string{"/data/with#anchor", "/etc/conf#local"},
		},
		{
			name: "\\r\\n行尾被TrimSpace吃掉",
			in:   "alpha\r\nbeta\r\ngamma",
			want: []string{"alpha", "beta", "gamma"},
		},
		{
			name: "Windows CRLF带注释混排",
			in:   "C:\\Users\\foo\r\n# 注释\r\nC:\\Program Files\\bar\r\n",
			want: []string{`C:\Users\foo`, `C:\Program Files\bar`},
		},
		{
			name: "空val：仅含空白字符的行被过滤",
			in:   "/real\n   \n\t\n/also-real",
			want: []string{"/real", "/also-real"},
		},
		{
			name: "单行无换行符",
			in:   "/single/path",
			want: []string{"/single/path"},
		},
		{
			name: "尾随换行不引入空val",
			in:   "/a\n/b\n",
			want: []string{"/a", "/b"},
		},
		{
			name: "全空+全注释混合仍返回nil",
			in:   "\n# c1\n   \n# c2\n",
			want: nil,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			got := parseMultilineLines(tt.in)
			if !reflect.DeepEqual(got, tt.want) {
				t.Errorf("parseMultilineLines(%q) = %#v, want %#v", tt.in, got, tt.want)
			}
		})
	}
}
