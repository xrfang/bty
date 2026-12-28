package main

import (
	"bty/gateway"
	"bty/internal"
	"bty/serve"
	"context"
	"fmt"
	"os"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/act"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/sandbox"
)

func main() {
	hap.DebugMode(true) //当发生panic的时候，要求输出stack trace给前端，不要修改这句话！
	sandbox.Init()
	act.SetLogWriter(nil) //act.Log的输出不写到console，后续会配置写道yal logger
	if os.Getuid() == 0 {
		setup() //该函数会退出程序，无论如何后续代码不会执行
	}
	cmd := &cli.Command{
		Name:        "bty",
		Usage:       "Bot.any: from seeds to solutions",
		Description: "Web based AI assistant",
		Version:     internal.VersionWithHash(),
		Flags: []cli.Flag{
			&cli.IntFlag{
				Name:  "port",
				Usage: "服务端口",
				Value: internal.DefaultPort,
			},
			&cli.StringFlag{
				Name:  "workdir",
				Usage: "工作路径（默认为~/.local/share/botany）",
			},
		},
		Commands: []*cli.Command{
			{
				Name:   "serve",
				Usage:  "启动agent服务",
				Action: serve.Handler,
			},
			{
				Name:  "gateway",
				Usage: "启动gateway服务",
				Arguments: []cli.Argument{
					&cli.StringArg{
						Name:      "name",
						UsageText: "<name>",
					},
				},
				Flags: []cli.Flag{
					&cli.StringFlag{
						Name:  "https",
						Usage: "启用 HTTPS 并通过 ACME 自动签发证书；参数为域名（如 example.com），不传则用 HTTP",
					},
					&cli.StringFlag{
						Name:  "data-ports",
						Usage: "数据面端口范围 low:high（默认 port+1:port+100）",
					},
				},
				OnUsageError: func(ctx context.Context, cmd *cli.Command, err error, isSubcommand bool) error {
					return err
				},
				Action: gateway.Handler,
			},
			{
				Name:      "init",
				Usage:     "初始化或重置管理员帐号（打印临时密码）",
				ArgsUsage: "<admin>",
				Arguments: []cli.Argument{
					&cli.StringArg{Name: "admin", UsageText: "<admin>"},
				},
				Action: userInitCmd,
			},
			{
				Name:  "config",
				Usage: "管理全局配置",
				Commands: []*cli.Command{
					{
						Name:   "list",
						Usage:  "列出所有可查看的配置项",
						Action: configListCmd,
					},
					{
						Name:      "get",
						Usage:     "获取单个配置项的当前值",
						ArgsUsage: "<key>",
						Action:    configGetCmd,
					},
					{
						Name:      "set",
						Usage:     "设置单个配置项",
						ArgsUsage: "<key> <val>",
						Action:    configSetCmd,
					},
				},
			},
			{
				Name:        "install",
				Usage:       "安装 Bot.any Agent 服务",
				Description: `如果需要安装Gateway服务，需使用sudo执行安装`,
				Action:      installEntry,
			},
			{
				Name:  "dearmor",
				Usage: "检测并修复沙箱的 AppArmor 限制（执行了修复则退出码为 1）",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "force",
						Usage: "跳过探测，无条件安装 profile",
					},
				},
				Action: serve.Dearmor,
			},
			{
				Name:  "prepare",
				Usage: "运行环境自检（浏览器、沙箱等）；默认只报告，--fix 才修复",
				Flags: []cli.Flag{
					&cli.BoolFlag{
						Name:  "fix",
						Usage: "自动修复可修复项",
					},
					&cli.StringFlag{
						Name:  "step",
						Usage: "只检查指定步骤（sandbox/boundary/ro_paths/mounts/browser/linger）",
					},
					&cli.BoolFlag{
						Name:  "json",
						Usage: "以 JSON 输出（供脚本 / 界面消费）",
					},
				},
				Action: serve.Prepare,
			},
			{
				Name:   "uninstall",
				Usage:  "卸载 Bot.any 服务（root 卸 Gateway，普通用户卸 Agent）",
				Action: uninstallEntry,
			},
			schemaCmd(),
		},
	}
	if err := cmd.Run(context.Background(), os.Args); err != nil {
		fmt.Fprintln(os.Stderr, "ERROR:", err)
		os.Exit(1)
	}
}
