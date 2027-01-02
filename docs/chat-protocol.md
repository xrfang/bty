# agent聊天协议

## 术语和约定

- 聊天消息有几个关键属性（这里是概念，具体属性名称参考当前实现，如果当前实现不能提供这些属性，需要修改）：
  - recipient：接收方，由role-id和agent-id构成
  - room：聊天频道ID。在我们的设计体系/数据库结构中叫channel，为了避免和go语言的channel重名，后续讨论就叫room
  - timestamp：纳秒级unix时间戳，消息收到的时间，全局流水，用于消息水位线，也可以用于获取消息本身（我建议直接用这个时间戳标定消息，极小的概率有重复，从源头消除即可，这点可以讨论）
- 下文凡是提及消息发送给某个接收方指的是将消息的timestamp发送给它。消息本体一律通过api主动获取。
- 下文用agent session来指代我们原有的人和llm聊天（非聊天室）会话。

## message loop
 
每个agent有一个message loop（goroutine），连接gateway的时候注册身份，用longpoll方式接收信息。**注意**：每个agent一个连接，不是每个role一个连接，每个agent可能有多个role。

message loop收到消息后，判断消息的recipient，如果它已经有一个go channel了，就直接将消息发送到这个channel，如果没有，就新建一个channel并为这个channel配一个goroutine（下称chat loop），然后再发送消息给这个channel。

## chat loop

chat loop是一个死循环，类似这样的结构：

```
var llmActive atomic.Bool
var lastMessage atomic.Int64

for msg := <- msgSink {
    lastMessage.Store(msg.timestamp)
    if !llmActive.Load() {
        llmActive.Store(true)
        go func(msg *Message) { //下面将这个函数称为“think loop”
            defer llmActive.Store(false)
            //TODO: handle message...
        }(msg)
    }   
}
```

## follow / unfollow

设计文档已经写了，我们这个聊天体系follow是自动的，可以是在一个room中发言（主动），也可以是被别人@（被动）。而unfollow需要提供一个API（应该已经有了），llm可以调用这个api通知gateway退出某个room。

## think loop

llm处理消息的流程和设计要点：

1. 需要有一个独立的agent session去保存发给llm的消息历史，这个session要有独立的提示词、独立的历史压缩策略等等，这个可以先设计一个粗的，后续逐步细化。
2. 需要通过lastMessage和传入的消息timestamp去比对，从gateway获取增量消息。从chatroom过来的消息在agent session中做为“用户消息”输入。这个也需要细化设计。
3. 提示词中需要告诉llm，如果需要回复，需要调用一个replyChat工具，replyChat工具会将llm回复的消息包装到chatroom的Message格式中发送到一个队列中，而这个队列会执行流控确保llm发言不会过快。
4. 调用replyChat工具后，当前think loop就会终结
5. 潜在的问题是如何防止死锁，timeout，这个可以单独列出来作为风险点讨论，但我希望是作为第二层级的，先跑通happy path。