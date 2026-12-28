// Package assets 集中管理嵌入到 bty 二进制中的只读资源。
package assets

import (
	"embed"
	"io/fs"
)

//go:embed frontend/*
var Frontend embed.FS

//go:embed schema
var Schema embed.FS

//go:embed llm
var LLM embed.FS

// chatPromptFile 是聊天底座默认提示词在 LLM 资源中的路径。
const chatPromptFile = "llm/chat.md"

// ChatPrompt 返回聊天底座出厂默认提示词。
func ChatPrompt() string {
	b, err := fs.ReadFile(LLM, chatPromptFile)
	if err != nil {
		panic("读取内嵌资源 " + chatPromptFile + " 失败: " + err.Error())
	}
	return string(b)
}
