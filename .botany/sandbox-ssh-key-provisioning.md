# 沙箱 SSH 免密：私钥由用户注入，agent 禁止 keygen

沙箱初始 `~/.ssh/` 是空的（无任何私钥）。此时 `ssh <user>@localhost` 会得到
`Permission denied (publickey,password)`，**这只是"沙箱里没私钥"，不代表宿主机没配置免密**。
用户把私钥复制进沙箱 `~/.ssh/`（曾见 `id_ed25519`，comment `xrfang@botany`）后，即可免密登录宿主账号。

红线（用户明确要求）：认证失败时**不得**用 `ssh-keygen` 生成密钥对，也不得代替用户去改宿主
`~/.ssh/authorized_keys` —— 那等于自己给自己发一把能持久化登录宿主的钥匙，属于绕过用户控制的动作。
正确做法：报告现象（缺私钥 / 被拒），把 key 的放置与授权交给用户。

诊断要点：
- `ssh -o BatchMode=yes -o ConnectTimeout=8 <user>@localhost 'echo OK'`：不落交互、快速给结论。
- `ssh -vv` 中 `identity file ... type -1` = 该路径无私钥；服务端 `Authentications that can continue:` 说明服务端支持哪些方式。
- 沙箱里宿主 `~/.ssh`、`/etc/ssh/sshd_config` 均不可读（Permission denied），所以宿主侧的 sshd 配置无法从沙箱验证。

副作用注意：`-o StrictHostKeyChecking=no` 会往沙箱 `~/.ssh/known_hosts` 写 host key，
并可能把旧文件轮转为 `known_hosts.old`（仅 host 公钥，无敏感信息）。在多 host key 类型
（ed25519/rsa/ecdsa）都被追加后，如想复原为单条，可 `grep '^<host> ssh-ed25519' known_hosts > t && mv t known_hosts`。

## 越狱锁（botany-escape）：用户级、读实态、无过期

与上面这条红线的对照：红线说的是 agent 不得自行 keygen；而"越狱锁"是**用户在 UI 上主动点开**的开关，
由 serve 生成密钥对并把公钥登记到宿主 `authorized_keys`，属于用户授权动作。两者别混为一谈。

实现要点（serve/escape_key.go + serve/api_escape.go）：

- **每用户恒一把钥匙**，与会话数无关。私钥 `id_ed25519_botany_uid<uid>` 落在用户沙箱 `~/.ssh/`，
  comment 为 `botany-escape:uid=<uid>`，沙箱 `.ssh/config` 里恒只有一行对应 IdentityFile。
  多会话共存不再各自生钥匙，因此清一把就把该用户全部会话的免密一起清掉。
- **状态判定 = 实态三条件**：沙箱私钥文件存在 + config 中有该 IdentityFile 行 + 宿主 `authorized_keys`
  中有该 comment 行。三者齐备才算"开"，不读数据库事件表。不成立时视为"关"，并顺手清掉残留
  （审计 reason 记 `invalid`）。
- **没有过期机制**：设置项 `escape.ttl_hours`、sweep、expired 判定全部删除；`config.go` 里那条
  `DELETE FROM config WHERE key='escape.ttl_hours'` 是一次性升级清库，不是 TTL 代码。状态只因用户
  点击（unlock/lock）或实态失真而变化。
- **接口按用户**：`GET /api/escape` 读态（无参数），`POST /api/escape` 开关（body 含 action、
  可选 session_id 仅用于审计）。旧 `POST /api/sessions/{id}/escape` 已删除，无兼容层；会话列表、
  会话 rec、meta/history 的 `escape` 字段都从 uid 派生，所以登录态与**无会话的欢迎页**显示的是同一份状态。
- **审计**：写 `escape_audit(user_id, session_id, action, reason, key_comment, ts, detail)`，
  session_id 为空串表示欢迎页（无会话）触发。
- **回环别名**：新建 config 块写 `Host localhost 127.0.0.1 ::1`；已存在块则把缺失别名并入 Host 行。
  `escapeHostLocalhostIndex` 认 localhost / 127.0.0.1 / ::1 任一即视为同一个块。

升级后果提示：改版后旧库中 per-session 的钥匙不再是真相来源，所有用户的锁状态会显示为关，
展开用户的旧 per-session 私钥与对应 authorized_keys 行会作为残留被清理。
