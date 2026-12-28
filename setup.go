package main

import (
	"context"
	"fmt"
	"io/fs"
	"os"
	"os/exec"
	"os/user"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"bty/gateway"
	"bty/internal"
	"bty/internal/certmgr"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/act"
)

func getUser(cmd *cli.Command) (u *user.User) {
	if login := cmd.String("user"); login != "" {
		act.Ensure(user.Lookup(login)).Scan(&u)
	} else {
		buf, _ := os.ReadFile("/proc/self/loginuid")
		uidstr := strings.TrimSpace(string(buf))
		act.Ensure(user.LookupId(uidstr)).Scan(&u)
	}
	return
}

// gatewayCertifyCmd 是root模式下`bty gateway`的执行体：续期cert（如启用 HTTPS），
// 然后fork非root子进程启动gateway服务。
func gatewayCertifyCmd(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	var uid, gid int
	u := getUser(cmd)
	act.Ensure(strconv.Atoi(u.Uid)).Scan(&uid)
	act.Ensure(strconv.Atoi(u.Gid)).Scan(&gid)
	act.Assert(uid != 0, "gateway-certify: failed to get non-root uid")
	workDir := cmd.String("workdir")
	if workDir == "" {
		// gateway 独立 workdir：严禁与 serve（agent）共享 ~/.local/share/botany。
		// 不论 http/https 都要计算并透传，否则子进程回落到 agent 目录。
		workDir = internal.DefaultGatewayWorkdir
	}
	// 子进程非 root 无法在 /var/lib 下建目录，由 root 侧先建好并 chown 到运行用户
	act.Assert(internal.EnsureDataDir(workDir, "gateway", uid, gid))
	https := cmd.String("https")
	if https != "" {
		certsDir := filepath.Join(workDir, "certs")
		cm := &certmgr.CertManager{Domain: https, Store: certsDir}
		act.Assert(cm.Init())
		// acmeDir 返回证书存储下的 ACME 账号目录路径
		acmeDir := func(store string) string { return filepath.Join(store, "acme") }
		if rc := cm.CheckCert(ctx); rc != 0 {
			// 需要申请：先改名强制申请，避免 certmagic 对已有资源 no-op 的语义陷阱
			oldDir := certsDir + ".old"
			if _, statErr := os.Stat(certsDir); statErr == nil {
				// 上次失败可能残留非空 oldDir，先清掉再改名
				os.RemoveAll(oldDir)
				act.Assert(os.Rename(certsDir, oldDir))
				// ACME 账号受 IP 级限流保护，必须跨申请保留，否则每次失败
				// 重试都重新注册账号，会触发 Let's Encrypt 429
				if _, err := os.Lstat(acmeDir(oldDir)); err == nil {
					act.Assert(os.Rename(acmeDir(oldDir), acmeDir(certsDir)))
				}
			}
			cm = &certmgr.CertManager{Domain: https, Store: certsDir}
			act.Assert(cm.Init())
			if _, err := cm.EnsureCert(ctx); err != nil {
				// 申请失败：旧证书未过期则改回继续服务，否则启动失败
				if _, statErr := os.Stat(oldDir); statErr == nil {
					cmOld := &certmgr.CertManager{Domain: https, Store: oldDir}
					act.Assert(cmOld.Init())
					if cmOld.CheckCert(ctx) == 1 {
						return fmt.Errorf("gateway: 证书申请失败且旧证书已过期或不存在: %w", err)
					}
					// 回滚前先抢救本次可能新注册的 ACME 账号
					var savedAcme string
					if _, err := os.Lstat(acmeDir(certsDir)); err == nil {
						savedAcme = acmeDir(certsDir) + ".save"
						act.Assert(os.Rename(acmeDir(certsDir), savedAcme))
					}
					os.RemoveAll(certsDir)
					act.Assert(os.Rename(oldDir, certsDir))
					if savedAcme != "" {
						os.RemoveAll(acmeDir(certsDir))
						act.Assert(os.Rename(savedAcme, acmeDir(certsDir)))
					}
				} else {
					return fmt.Errorf("gateway: 证书申请失败且无旧证书可用: %w", err)
				}
			} else {
				// 申请成功，删除旧证书目录
				os.RemoveAll(oldDir)
			}
		}
		act.Assert(filepath.WalkDir(certsDir, func(p string, d fs.DirEntry, e error) error {
			act.Assert(e)
			act.Assert(os.Chown(p, uid, gid))
			return nil
		}))
	}
	self, err := os.Executable()
	act.Assert(err)
	args := []string{"gateway", "--port", strconv.Itoa(cmd.Int("port"))}
	if workDir != "" {
		args = append(args, "--workdir", workDir)
	}
	if https != "" {
		args = append(args, "--https", https)
	}
	if dp := cmd.String("data-ports"); dp != "" {
		args = append(args, "--data-ports", dp)
	}
	act.Assert(gateway.SetupDataPorts(cmd.String("data-ports"),
		gateway.CountFlagOccurrences(os.Args, "data-ports"), cmd.Int("port")))
	if gwName := cmd.StringArg("name"); gwName != "" {
		args = append(args, gwName)
	}
	child := exec.Command(self, args...)
	child.SysProcAttr = &syscall.SysProcAttr{
		Credential: &syscall.Credential{
			Uid: uint32(uid),
			Gid: uint32(gid),
		},
	}
	child.Stdout = os.Stdout
	child.Stderr = os.Stderr
	act.Assert(child.Start())
	pid := []byte(strconv.Itoa(child.Process.Pid))
	act.Assert(os.WriteFile("/run/botany-gateway.pid", pid, 0644))
	os.Exit(0) // 不 Wait：父进程立即退出，子进程被 init 接管
	return nil
}

// setup只在root身份执行时运行。root模式下install/uninstall/gateway
// 三个子命令都挂在这里；非 root 走 main.go 的 cli.Command。
func setup() {
	cmd := &cli.Command{
		Version: internal.VersionWithHash(),
		Flags: []cli.Flag{
			&cli.IntFlag{Name: "port", Usage: "服务端口", Value: internal.DefaultPort},
			&cli.StringFlag{Name: "workdir", Usage: "工作路径（默认为 /var/lib/botany）"},
			&cli.StringFlag{Name: "data-ports", Usage: "数据面端口范围 low:high（默认 port+1:port+100）"},
		},
		Commands: []*cli.Command{
			{Name: "gateway", Usage: "以 gateway 模式启动", Action: gatewayCertifyCmd,
				Arguments: []cli.Argument{
					&cli.StringArg{Name: "name", UsageText: "<name>"},
				},
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "https", Usage: "启用 HTTPS，参数为域名"},
					&cli.StringFlag{Name: "user", Usage: "目标运行用户"},
				}},
			{Name: "install", Usage: "安装 Bot.any Gateway 服务", Description: "如果需要安装Agent服务，请以普通用户身份执行安装", Action: installCmd,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "user", Usage: "目标运行用户"},
				}},
			{Name: "uninstall", Usage: "卸载 systemd 服务", Action: uninstallCmd,
				Flags: []cli.Flag{
					&cli.StringFlag{Name: "user", Usage: "目标运行用户"},
				}},
			schemaCmd(),
		},
	}
	ctx, cancel := context.WithTimeout(context.Background(), 3*time.Minute)
	defer cancel()
	if err := cmd.Run(ctx, os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
	os.Exit(0)
}
