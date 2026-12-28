# Ubuntu 24.04+ 沙箱启动失败（AppArmor 限制非特权 user namespace）分析与修复方案

> 状态：**已实现**。落地为 `bty dearmor` 子命令（`serve/sandbox_repair.go` 的 `Dearmor` / `doRepair`），实现方式比本文设计的提权降级链更简洁（无 polkit 链，直接在终端确认后装 AppArmor profile 并重 exec）。本文保留作背景与根因分析参考。

## 现象

在 Ubuntu 24.04 及之后版本（含 26.10）上，sandbox 工具调用失败：

```
sandbox initcfg failed (mount: failed to make root slave: permission denied)
```

旧系统（如 Zorin OS、Ubuntu 23.04 及之前）上同一二进制正常。

## 根因分析

调用链：

1. `go.xrfang.cn/sandbox` 的 `RunContext` 以
   `CLONE_NEWUSER | CLONE_NEWNS | CLONE_NEWPID`（网络隔离开启时再加 `CLONE_NEWNET`）
   re-exec 自身，并在 uid/gid mapping 中把宿主 uid 映射为 userns 内的 root。
2. 子进程进入 `Init()` → `mount()`，执行：

   ```go
   // mount.go
   unix.Mount("", "/", "", unix.MS_REC|unix.MS_SLAVE, "")
   ```

3. 该 mount 调用返回 `EPERM`。

关键点：**userns 本身创建成功了**（错误由子进程打印，说明已进入沙箱初始化分支），
被拒的是 mount 系统调用。

原因：Ubuntu 从 24.04 起默认开启

```
kernel.apparmor_restrict_unprivileged_userns = 1
```

开启后，非特权进程创建的 user namespace 会被自动套上一个受限的 AppArmor
profile，该 profile **禁止 mount() 系统调用**。因此即使进程在 userns 内持有
"root" 身份，`make-rslave /` 依然 EPERM。Landlock 部分尚未执行到，与此无关。

验证方法：

```bash
sysctl kernel.apparmor_restrict_unprivileged_userns   # 预期输出 = 1
sudo dmesg | grep -i apparmor | tail                   # 可见对宿主进程的 DENIED mount 记录
```

## 临时修复（运维级，重启后还原）

```bash
sudo sysctl -w kernel.apparmor_restrict_unprivileged_userns=0
```

不写入 `/etc/sysctl.d/` 即不持久化，重启自动恢复系统默认，零残留。

## 长期方案：程序化检测 + 用户授权 + polkit 提权

目标：bty 自行检测到此问题后，弹框向用户说明并请求授权，用户确认后由 bty
完成修复（推荐 AppArmor profile 白名单方案），全程 bty 进程不经手用户密码。

### 提权策略降级链

polkit 在桌面发行版（GNOME/KDE/XFCE/Cinnamon）接近普适，但最小化安装、
平铺 WM、SSH 会话、Flatpak/Snap 沙箱化场景下可能缺失或不可用。因此
polkit 只能作为首选路径，不能作为依赖，需按序降级：

1. **pkexec**（桌面首选）：探测 `pkexec true` 的返回码——成功或有认证框均算可用；
   返回 "not authorized" / "no authentication agent" 则降级。
   认证框由系统 polkit agent 弹出，密码不经过 bty。
2. **sudo -A + SUDO_ASKPASS**：会话有 `$DISPLAY`/`$WAYLAND` 但无 polkit agent 时，
   用 askpass 助手（依次尝试 zenity → kdialog → 自绘 GTK 小窗）取密码，
   密码由 askpass 子进程直接经管道交给 sudo，仍不经过 bty 进程。
3. **终端 sudo**：纯 TTY/SSH 环境下 `sudo -S`，由 sudo 自行管理密码回显。
4. **兜底**：打印修复脚本路径与执行命令，请用户手动执行后点"我已执行，重新检测"闭环。

每一层执行后都运行同一个验证探测，成功即收工；降级链对上层逻辑透明，
差异仅在"如何拿到提权"。

### 修复动作（方案 A：AppArmor profile 白名单）

profile 模板（attachment 路径 = `os.Executable()` 的真实路径）：

```
abi <abi/4.0>,
include <tunables/global>

profile bty-sandbox /path/to/bty-host flags=(unconfined) {
  userns,

  include if exists <local/bty-sandbox>
}
```

安装命令（经上述提权链执行，脚本需幂等）：

```sh
install -m644 /tmp/bty-sandbox-profile /etc/apparmor.d/bty-sandbox
apparmor_parser -r /etc/apparmor.d/bty-sandbox
```

说明：

- `userns,` 规则允许该二进制创建带 mount 权限的 userns，其他程序仍受限制；
  需要 AppArmor 4.x（`abi <abi/4.0>`），Ubuntu 24.04+ 满足。
  检测到 AppArmor 3.x 的老发行版时降级为 sysctl 方案（方案 B）或提示不支持。
- profile 生效无需重启 bty：沙箱是 re-exec 自身，新 exec 的子进程立即挂上新 profile。
- **attachment 路径稳定性**：若写死 `os.Executable()`，用户升级/移动二进制后 profile
  失效。建议 bty 宿主安装到固定路径（如 `/opt/sensethink/bty/`），或 profile 中使用 glob。

### 检测/探测函数

建议在 `go.xrfang.cn/sandbox` 库中新增：

```go
// ProbeUserNSMount 返回在新建 userns+mountns 内执行 make-rslave / 的结果。
// nil 表示沙箱可用；EPERM 且 sysctl 限制开启时，调用方可触发修复流程。
func ProbeUserNSMount() error
```

实现即 `run.go` 中 clone 逻辑的极简版：fork +
`CLONE_NEWUSER|CLONE_NEWNS` + `Mount("", "/", MS_REC|MS_SLAVE, "")`。
判定条件：探测返回 EPERM **且**
`/proc/sys/kernel/apparmor_restrict_unprivileged_userns` 为 1，才认定是本问题，
避免误报（其他原因的 EPERM 不应触发修复弹框）。

### 流程总览

```
1. 检测（无需权限）：ProbeUserNSMount() 失败 + sysctl == 1
2. bty 弹说明框：将安装 AppArmor profile 允许沙箱创建 user namespace
3. 用户确认 → 写 profile 到临时文件（用户权限）
4. 提权链执行 install + apparmor_parser（系统弹原生认证框）
5. 重跑探测验证，成功则提示"已修复，无需重启"；失败则走降级链/兜底
```

### 工程注意点

- pkexec 环境下没有用户 HOME/显示变量，执行脚本必须完全自包含（临时文件用绝对路径）。
- 修复脚本必须幂等（重复执行无害），手动执行与自动执行共用同一份脚本。
- 方案 B（全局 sysctl）作为老发行版/无 AppArmor 场景的降级选项时，应明确告知
  用户其影响面（放开所有非特权 userns），并同样提供还原说明。
