package task

import (
	"strings"
	"testing"
)

func TestTruncateRunes(t *testing.T) {
	if got := truncateRunes("短文本", 10); got != "短文本" {
		t.Fatalf("未超长不应截断: %q", got)
	}
	long := strings.Repeat("字", 5000)
	got := truncateRunes(long, 4096)
	if !strings.HasPrefix(got, strings.Repeat("字", 4096)) {
		t.Fatal("截断前缀不符")
	}
	if !strings.HasSuffix(got, "…[截断，共5000字]") {
		t.Fatalf("截断标注不符: %q", got[len(got)-30:])
	}
}
