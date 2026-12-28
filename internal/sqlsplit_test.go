package internal

import "testing"

// 切分陷阱用例：字符串/注释/标识符/触发器体内的分号不能被当作语句边界。
func TestSplitSQL(t *testing.T) {
	cases := []struct {
		name string
		sql  string
		want int
	}{
		{"触发器体内分号", "CREATE TRIGGER tr AFTER INSERT ON t BEGIN INSERT INTO log VALUES (new.id); UPDATE t SET n = 1 WHERE id = new.id; END;", 1},
		{"字符串内注释与分号", "CREATE TABLE a (x TEXT DEFAULT 'a;--b');", 1},
		{"块注释内分号", "CREATE TABLE b (x INT /* ; -- ; */);", 1},
		{"连续分号", "CREATE TABLE c (id INT);;", 1},
		{"纯注释文件", "-- just a comment\n/* block */", 0},
		{"普通多语句", "CREATE TABLE d (id INT); CREATE INDEX idx ON d(id);", 2},
		{"方括号标识符内分号", "CREATE TABLE [e;x] (id INT);", 1},
		{"末句无分号", "CREATE TABLE f (id INT)", 1},
	}
	for _, c := range cases {
		if got := splitSQL(c.sql); len(got) != c.want {
			t.Errorf("%s: 期望 %d 条，实际 %d 条：%q", c.name, c.want, len(got), got)
		}
	}
}
