# 沙箱只读授权的风险边界

- 只读授权残余风险是**越权读/信息泄露**，写破坏由 landlock RO + serve 普通用户身份 DAC 双重兜底，可放心。
- 授权面 = LLM 可读数据面（白盒威胁模型，agent 可能外传内容）：只读 ≠ 无风险，泄露面随授权面线性增长。
- /var/lib 整体授权风险由本机服务决定。高风险子目录：docker/、containerd/（镜像层含 secrets）、mysql/、postgresql/、NetworkManager/（WiFi 密码）、php/sessions/（登录态）、openssh/、tor/、samba/、private/（systemd 私有状态）、snapd/。低风险示例：dpkg、texmf。
- /var 整体在 /var/lib 之上增量风险：/var/log（日志含敏感）、/var/mail、/var/spool、/var/tmp（他人临时文件）、/var/backups、/var/crash。
- landlock 规则 open() 添加、跟随 symlink（规则落解析后 inode）：单独授权 /var/run 会把 rule 落在 /run 上，开放整个 /run 树（docker.sock 等）——高危；仅授权 /var 目录本身默认不穿透（白名单语义），但依赖 sandbox 库实现，扩大授权后需实测 `ls /var/run` 验证。
- 原则：最小授权；扩大前先 `ls /var/lib` 盘点本机服务；按子目录精确授权优于整树授权。
