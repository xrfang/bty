package serve

import (
	"encoding/json"
	"io/fs"
	"sort"

	"bty/assets"

	"go.xrfang.cn/act"
)

// SystemTaskDef 定义一个系统后台任务。
// 元数据（name/description/温度/tokens/rounds/reasoning/prompt）从
// system_tasks 目录加载，启动时读入内存，运行期只读。
type SystemTaskDef struct {
	Key         string // 任务标识，由 system_tasks/{Key}/ 目录名给定
	Name        string // UI 显示名
	Description string // UI 描述
	Temperature float64
	MaxTokens   int
	MaxRounds   int
	Reasoning   string
	Prompt      string // 从 system_tasks/{Key}/prompt.md 读
}

// systemTaskSeeds 在启动时由 loadSystemTaskSeeds 填充；运行期只读。
var systemTaskSeeds []SystemTaskDef

// loadSystemTaskSeeds 读取 system_tasks/ 下所有子目录，返回按 Key 排序的种子列表。
// 目录名 = Key；profile.json + prompt.md 任一缺失或格式错误都会 panic。
func loadSystemTaskSeeds() []SystemTaskDef {
	entries, err := fs.ReadDir(assets.LLM, "llm")
	act.Assert(err)

	seeds := []SystemTaskDef{}
	for _, e := range entries {
		if !e.IsDir() {
			continue
		}
		key := e.Name()
		dir := "llm/" + key

		metaData, err := assets.LLM.ReadFile(dir + "/profile.json")
		act.Assert(err)
		var meta struct {
			Name        string  `json:"name"`
			Description string  `json:"description"`
			Temperature float64 `json:"temperature"`
			MaxTokens   int     `json:"max_tokens"`
			MaxRounds   int     `json:"max_rounds"`
			Reasoning   string  `json:"reasoning"`
		}
		act.Assert(json.Unmarshal(metaData, &meta), "解析 %s/profile.json 失败", dir)
		act.Assert(meta.Name != "", "%s/profile.json 缺少 name", dir)
		act.Assert(meta.Temperature >= 0 && meta.Temperature <= 2,
			"%s/profile.json temperature 必须在 [0,2] 区间", dir)
		act.Assert(meta.MaxTokens > 1,
			"%s/profile.json max_tokens 必须 > 1", dir)
		// max_rounds >= 1；=1 表示一次性任务（system tasks 通常如此）
		if meta.MaxRounds == 0 {
			meta.MaxRounds = 1
		}
		act.Assert(meta.MaxRounds >= 1,
			"%s/profile.json max_rounds 必须 >= 1", dir)
		if meta.Reasoning == "" {
			meta.Reasoning = "auto"
		}

		promptData, err := assets.LLM.ReadFile(dir + "/prompt.md")
		act.Assert(err)

		seeds = append(seeds, SystemTaskDef{
			Key:         key,
			Name:        meta.Name,
			Description: meta.Description,
			Temperature: meta.Temperature,
			MaxTokens:   meta.MaxTokens,
			MaxRounds:   meta.MaxRounds,
			Reasoning:   meta.Reasoning,
			Prompt:      string(promptData),
		})
	}

	sort.Slice(seeds, func(i, j int) bool {
		return seeds[i].Key < seeds[j].Key
	})
	return seeds
}

// getSystemTaskDef 按 key 查找系统任务定义；不存在返回 nil。
// systemTaskSeeds 由 loadConfig 启动时经 loadSystemTaskSeeds 填充。
func getSystemTaskDef(key string) *SystemTaskDef {
	for i := range systemTaskSeeds {
		if systemTaskSeeds[i].Key == key {
			return &systemTaskSeeds[i]
		}
	}
	return nil
}
