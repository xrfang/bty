package internal

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"os/exec"
	"path/filepath"
	"time"

	"go.xrfang.cn/yal"
)

// systemd unit 名称，安装（cmd）与自升级（serve/gateway）共用
const (
	GatewayService = "botany-gateway.service"
	AgentService   = "botany-agent.service"
)

// InstallBinary 校验 blob 的 sha256 后原子替换当前进程二进制，并延迟 restartDelay
// 重启指定 systemd user unit。返回错误信息，空串表示成功。替换成功后本函数先返回，
// 重启在后台 goroutine 中进行（调用方需先回包再让本函数执行重启）。
func InstallBinary(blob []byte, wantSha256, unit string, restartDelay time.Duration) string {
	sum := sha256.Sum256(blob)
	if hex.EncodeToString(sum[:]) != wantSha256 {
		return "sha256 校验失败，已放弃替换"
	}
	exe, err := os.Executable()
	if err != nil {
		return "定位自身失败: " + err.Error()
	}
	if exe, err = filepath.EvalSymlinks(exe); err != nil {
		return "定位自身失败: " + err.Error()
	}
	tmp, err := os.CreateTemp(filepath.Dir(exe), ".bty-update-*")
	if err != nil {
		return "写临时文件失败: " + err.Error()
	}
	tmpName := tmp.Name()
	if _, err := tmp.Write(blob); err != nil {
		tmp.Close()
		os.Remove(tmpName)
		return "写临时文件失败: " + err.Error()
	}
	if err := tmp.Close(); err != nil {
		os.Remove(tmpName)
		return "写临时文件失败: " + err.Error()
	}
	if err := os.Chmod(tmpName, 0o755); err != nil {
		os.Remove(tmpName)
		return "设置权限失败: " + err.Error()
	}
	if err := os.Rename(tmpName, exe); err != nil {
		os.Remove(tmpName)
		return "原子替换失败: " + err.Error()
	}
	// gateway 以 root 装在用户目录、由 system 级 unit 管理，无法用 systemctl --user
	// 重启；替换成功后延迟退出，靠 unit 的 Restart=always 拉起新二进制
	if unit == GatewayService {
		go func() {
			time.Sleep(restartDelay)
			yal.Log("selfinstall: gateway 替换完成，进程退出等待 systemd 重启")
			os.Exit(0)
		}()
		return ""
	}
	go func() {
		time.Sleep(restartDelay)
		out, err := exec.Command("systemctl", "--user", "restart", unit).CombinedOutput()
		if err != nil {
			yal.Log("selfinstall: 重启失败 unit={{unit}} err={{err}} out={{out}}", "unit", unit, "err", err.Error(), "out", string(out))
		} else {
			yal.Log("selfinstall: 重启成功 unit={{unit}} out={{out}}", "unit", unit, "out", string(out))
		}
	}()
	return ""
}
