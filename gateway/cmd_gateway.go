package gateway

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"time"
	"uuid"

	"bty/internal"
	"bty/internal/sec"

	"github.com/urfave/cli/v3"
	"go.xrfang.cn/act"
	"go.xrfang.cn/dbop/v2"
)

var (
	gwName     string //gateway的名称，会出现在TOTP信息中
	otpSec     string //otp密码用于生成OTP QR码以及做校验
	instanceID string //gateway启动时随机生成的实例标识；用作 /api/otp 与 /api/register 的鉴权，每次启动重生成
	// gwDBVar 是 gateway 主库句柄，供 device 表读写使用（device 表是全局状态，
	// 不随单个 handler 的 db 参数传递）。
	gwDBVar *sql.DB
)

// gwDB 返回 gateway 主库句柄。
func gwDB() *sql.DB { return gwDBVar }

// gatewayInfo 是写入 workdir/gateway_info 的运维信息
type gatewayInfo struct {
	PID int    `json:"pid"`
	Key string `json:"key"`
}

// Handler 是 `bty gateway` 子命令的入口。
func Handler(ctx context.Context, cmd *cli.Command) (err error) {
	defer act.Catch(&err)
	workDir := cmd.String("workdir")
	if workDir == "" {
		// gateway 独立 workdir：严禁与 serve（agent）共享 ~/.local/share/botany
		workDir = internal.DefaultGatewayWorkdir
	}
	act.Assert(internal.EnsureDataDir(workDir, "gateway", os.Getuid(), os.Getgid()))
	port := cmd.Int("port")
	var cf internal.Config
	cf.Load(port, workDir, "gateway")
	db := cf.DB()
	defer db.Close()
	gwDBVar = db
	// gateway 无 LLM，库结构差异只记录供 admin 页提醒人工处理
	checkSchema(db)

	// 主库结构自检已在 OpenDB 内完成，替换遗留的 .old 到此才可归档到升级备份目录
	internal.FinishUpgrade(workDir, "gateway")
	if name := cmd.StringArg("name"); name != "" {
		act.Assert(validateOTPAccount(name))
		saveOTPAccount(db, name)
		gwName = name
	} else if gwName = loadOTPAccount(db); gwName == "" {
		return fmt.Errorf("name没有提供（用于gateway在TOTP authenticator" +
			"中显示的账户名）\n命令行用法可参看bty gateway -h")
	}
	if otpSec = loadOTPSecret(db); otpSec == "" {
		otpSec = generateOTP(gwName)
		saveOTPSecret(db, otpSec)
	}
	register(db, workDir) // 注册 Gateway 路由
	// HTTPS 准备：失败即退（fail-fast），不在 listener 起来后逐个连接报错。
	act.Assert(initHTTPS(workDir, cmd.String("https")))

	act.Assert(SetupDataPorts(cmd.String("data-ports"),
		CountFlagOccurrences(os.Args, "data-ports"), port))
	// HTTP 安全头（防 MIME sniffing、点击劫持、referrer 泄露、CSP）。
	// 套在 DefaultServeMux 上，所有路由（hap + 裸 HandleFunc）都会带上这些头。
	// deviceMiddleware 在最内层：读 device cookie 查表定身份。
	srv := &http.Server{
		// accessLog 套最外层：redirectPlaintext 随后包在内层，明文 301 也会被记录。
		Handler:           accessLog(sec.Middleware(deviceMiddleware(http.DefaultServeMux))),
		Addr:              fmt.Sprintf(":%d", port),
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       90 * time.Second,
		WriteTimeout:      90 * time.Second,
	}
	instanceID = uuid.NewV4().String()
	// systemd 启动时 console 不可见，写 gateway_info 到 workdir 供运维读取（0600 防 world read）
	info := gatewayInfo{PID: os.Getpid(), Key: instanceID}
	data, _ := json.MarshalIndent(info, "", "    ")
	_ = os.WriteFile(filepath.Join(workDir, "gateway_info"), data, 0600)
	fmt.Printf("Bot.any %s gateway started, port=%d; instance=%s\n", internal.Version(), port, instanceID)
	// loginLimiter 后台清理：每 5 分钟扫一遍 idle key，兜底懒清理漏掉的纯增不减路径。
	// 不需要显式停（gateway 重启即结束 goroutine）。
	go func() {
		ticker := time.NewTicker(5 * time.Minute)
		defer ticker.Stop()
		for range ticker.C {
			loginLimiter.Sweep(time.Now())
		}
	}()
	// handshakeStore 后台过期清理：每 1 分钟扫一遍，删掉超过 handshakeTTL 的记录。
	// 防御纵深：init 鉴权挡住大部分 DoS，但保留清理防管理误操作/程序异常积累。
	go func() {
		ticker := time.NewTicker(time.Minute)

		defer ticker.Stop()
		for range ticker.C {
			sweepHandshakes(time.Now())
		}
	}()
	// device 表行清理：used 超过滑动窗口的行对应的客户端已长期不活跃，是垃圾数据。
	go func() {
		ticker := time.NewTicker(time.Hour)
		defer ticker.Stop()
		for range ticker.C {
			dbop.Exec(gwDB(), `DELETE FROM device WHERE used<?`,
				time.Now().Unix()-deviceIdleWindow)
		}
	}()
	// 聊天频道 30 天整频道清理（每小时扫一次）。
	startChatCleanup()
	if useTLS {
		srv.ConnContext = func(ctx context.Context, c net.Conn) context.Context {
			if pc, ok := c.(*peekConn); ok && pc.plaintext {
				return context.WithValue(ctx, plaintextCtx{}, true)
			}
			return ctx
		}
		srv.Handler = redirectPlaintext(srv.Handler)
		ln, err := net.Listen("tcp", srv.Addr)
		if err != nil {
			return err
		}
		return srv.Serve(&sniffListener{Listener: ln, tlsConfig: tlsConfig})
	}
	return srv.ListenAndServe()
}
