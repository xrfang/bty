package serve

import (
	"context"
	"encoding/json"
	"testing"

	"go.xrfang.cn/sandbox"
)

// init 补齐生产环境里 main() 做的 sandbox.Init()：prepare 的探测会 fork 沙箱子进程，
// 子进程 re-exec 的是当前测试二进制，没有这一步会重跑测试而不是进入探测分支。
func init() { sandbox.Init() }

func TestProbePrepSteps(t *testing.T) {
	loadConfig(18990, t.TempDir())
	items := probePrepSteps(context.Background(), "")
	if len(items) != len(prepStepKeys) {
		t.Fatalf("want %d items, got %d", len(prepStepKeys), len(items))
	}
	for _, it := range items {
		t.Logf("[%-8s] %-8s %s | %s", it.Status, it.Key, it.Detail, it.FixHint)
		if it.Key == "" || it.Status == "" {
			t.Fatalf("bad item: %+v", it)
		}
	}
	// --step 过滤
	if one := probePrepSteps(context.Background(), "mounts"); len(one) != 1 || one[0].Key != "mounts" {
		t.Fatalf("step filter failed: %+v", one)
	}
	// --json 报告体形状（与后续界面接口共用）
	b, err := json.Marshal(buildPrepReport(items))
	if err != nil {
		t.Fatalf("marshal report: %v", err)
	}
	var raw struct {
		Items   []map[string]any `json:"items"`
		Summary struct {
			Total int `json:"total"`
			OK    int `json:"ok"`
			Needs int `json:"needs_action"`
		} `json:"summary"`
	}
	if err := json.Unmarshal(b, &raw); err != nil {
		t.Fatalf("unmarshal report: %v", err)
	}
	if len(raw.Items) != len(prepStepKeys) || raw.Summary.Total != len(prepStepKeys) {
		t.Fatalf("bad report shape: %s", b)
	}
	for _, m := range raw.Items {
		for _, k := range []string{"key", "status", "detail", "fixable"} {
			if _, ok := m[k]; !ok {
				t.Fatalf("missing field %q in %v", k, m)
			}
		}
	}
	t.Logf("json: %s", b)
}
