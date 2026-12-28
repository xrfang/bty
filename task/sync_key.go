package task

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// SyncKeyFor 从 workdir 派生任务归属键：有 git remote 的项目用
// 规范化 host[:port]/repo#branch；无 git 用规范化绝对路径。
// workdir 必须是本机存在的绝对路径目录，否则报错（防止把 sync_key 等非路径
// 字符串误当 workdir 传入后被 Abs 兜底成假项目）。
func SyncKeyFor(workdir string) (string, error) {
	if !filepath.IsAbs(workdir) {
		return "", fmt.Errorf("workdir 必须是绝对路径: %q", workdir)
	}
	info, err := os.Stat(workdir)
	if err != nil {
		return "", fmt.Errorf("workdir 不存在: %q", workdir)
	}
	if !info.IsDir() {
		return "", fmt.Errorf("workdir 不是目录: %q", workdir)
	}
	remote, err := gitOutput(workdir, "remote", "get-url", "origin")
	if err != nil || remote == "" {
		return canonicalPath(workdir), nil
	}
	branch, err := gitOutput(workdir, "branch", "--show-current")
	if err != nil || branch == "" {
		return canonicalPath(workdir), nil
	}
	norm, ok := normalizeGitURL(strings.TrimSpace(remote))
	if !ok {
		return canonicalPath(workdir), nil
	}
	return norm + "#" + strings.TrimSpace(branch), nil
}

// BelongKeyFor 从 workdir 派生任务归属键：命中会话派生 workdir 模式时
// 归一到用户级归属键（hist 行，跨 session 共享）；否则原样委托 SyncKeyFor。
// 会话派生 workdir 形如 <workDir>/users/<login>/<sid>/workdir，由 chat/ask
// 对话容器创建 session 时派生，无 git、无独立项目语义；任务挂在此处会随
// session 消失，故归属上提到用户级。
var sessionWorkdirRe = regexp.MustCompile(`^(.*)/users/([^/]+)/[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}/workdir$`)

func BelongKeyFor(workdir string) (string, error) {
	if filepath.IsAbs(workdir) {
		if m := sessionWorkdirRe.FindStringSubmatch(workdir); m != nil {
			return m[1] + "/users/" + m[2], nil
		}
	}
	return SyncKeyFor(workdir)
}

// canonicalPath 返回 Clean 后的绝对路径（Clean 去尾部斜杠）。
func canonicalPath(p string) string {
	return filepath.Clean(p)
}

// gitOutput 在 workdir 中执行 git 子命令，返回去空白后的 stdout。
func gitOutput(workdir string, args ...string) (string, error) {
	cmd := exec.Command("git", append([]string{"-C", workdir}, args...)...)
	out, err := cmd.Output()
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(out)), nil
}

// normalizeGitURL 把 git remote URL 规范化为 host[:port]/repo 形式。
// 支持 ssh://git@host[:port]/path、[user@]host:path、http(s)://host[:port]/path；
// 统一去掉 scheme、用户名、.git 后缀。解析失败返回 ok=false。
func normalizeGitURL(u string) (string, bool) {
	u = strings.TrimSpace(u)
	u = strings.TrimSuffix(u, ".git")
	switch {
	case strings.HasPrefix(u, "ssh://"), strings.HasPrefix(u, "git://"),
		strings.HasPrefix(u, "http://"), strings.HasPrefix(u, "https://"):
		// scheme://[user@]host[:port]/path
		rest := u[strings.Index(u, "://")+3:]
		if i := strings.IndexByte(rest, '/'); i > 0 {
			host, path := rest[:i], rest[i+1:]
			host = stripUser(host)
			if host == "" || path == "" {
				return "", false
			}
			return host + "/" + path, true
		}
		return "", false
	case strings.Contains(u, "@") && strings.Contains(u, ":"):
		// git@host[:port]:path（scp 风格）
		rest := u[strings.LastIndex(u, "@")+1:]
		i := strings.IndexByte(rest, ':')
		if i <= 0 || i == len(rest)-1 {
			return "", false
		}
		return rest[:i] + "/" + rest[i+1:], true
	default:
		// host:path（scp 风格，user@ 前缀可选，如 go.xrfang.cn:git/bty.git）
		rest := u[strings.LastIndex(u, "@")+1:]
		i := strings.IndexByte(rest, ':')
		if i <= 0 || i == len(rest)-1 {
			return "", false
		}
		return rest[:i] + "/" + rest[i+1:], true
	}
}

// stripUser 去掉 host 部分的 user@ 前缀。
func stripUser(host string) string {
	if i := strings.LastIndex(host, "@"); i >= 0 {
		return host[i+1:]
	}
	return host
}
