---
name: runtime-output-rules
description: 编写或评审任何会输出给软件使用者的字符串时使用；纯内部日志与开发调试输出不用
---


# 运行时输出铁律
严禁在代码中写**用户**（软件使用者）可见的、表示开发进度的字符串。用户所见的文字（包括GUI界面和命令行）必须是软件功能所需的，绝对**不允许写与开发进度/状态相关的内容**。

## 反例：软件启动slogan携带开发中标识

```
fmt.Printf("Bot.any gateway (stub) listening at http://%s\n", addr)
```

这里不应该有`（stub）`

## 反例：CLI Usage 携带"未来 step"引用

```
Usage: "以 gateway 模式启动（控制面 + agent 注册；数据面转发见 Step B）"
```

这里不应该有 `（... 数据面转发见 Step B）` —— 把应该给开发者阅读的信息暴露给操作者
