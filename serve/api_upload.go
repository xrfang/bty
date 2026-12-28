package serve

import (
	"crypto/md5"
	"encoding/hex"
	"errors"
	"fmt"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"go.xrfang.cn/act"
	"go.xrfang.cn/goup"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// registerUploadRoute 在 loadConfig 之后调用，注册 /upload 到 goup handler。
// 用 http.HandlerFunc 包装，使每次请求都按当前 workDir 创建 handler，避免测试中 workDir 变化导致串扰。
func registerUploadRoute() {
	http.Handle("/upload", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cfg := &goup.Config{
			Store:  workDir,
			Queue:  filepath.Join(workDir, ".goup_queue"),
			Limit:  uploadLimit(),
			Chunk:  UploadChunk,
			Check:  false, // 客户端不再算 digest（浏览器 SubtleCrypto 不支持 MD5）
			Verify: false, // 完整性由 transport 承担；audit log 仍会在 server 端算 MD5 入库
			Conns:  UploadConns,
			Iso:    true,
			CORS:   true,
		}
		h, err := goup.NewHandler(cfg)
		act.Assert(err)
		h.OnBeforeUpload(uploadBeforeUpload).
			OnAfterUpload(uploadAfterUpload)
		h.ServeHTTP(w, r)
	}))
}

// uploadBeforeUpload 在 goup 接收每一片数据前执行：
//  1. 从 device 中间件写入的 request context 取当前用户 uid（未登录则拒）；
//  2. 校验 URL 参数 t=<login>/<sid> 与当前 uid 一致；
//  3. 校验 name 格式（净化后的原始文件名）；
//  4. 校验 session 属于当前用户；
//  5. 将 tokenPtr 改写成规范的 "<login>/<sid>"，供 goup Iso 模式拼落盘路径。
func uploadBeforeUpload(tokenPtr *string, r *http.Request) error {
	uid := uidFromRequest(r)
	if uid == 0 {
		return fmt.Errorf("not logged in")
	}

	sid := *tokenPtr
	if strings.Contains(sid, "/") {
		parts := strings.SplitN(sid, "/", 2)
		if parts[0] != LoginOf(uid) {
			return fmt.Errorf("login mismatch")
		}
		sid = parts[1]
	}

	name := r.URL.Query().Get("name")
	if !validUploadName(name) {
		return fmt.Errorf("invalid name format")
	}

	if !sessionOwned(uid, sid) {
		return fmt.Errorf("session not owned by user")
	}

	*tokenPtr = "users/" + LoginOf(uid) + "/" + sid
	return nil
}

// uploadAfterUpload 在上传流程结束时触发（成功或失败都会进入）。
// 成功时将文件从 <sessionRoot>/<login>/<sid>/<name> 移到 .../uploads/<name>，
// 最后向前端返回 {path}（uploads 目录内绝对路径）。uploads 目录条目由 listDrawerEntries 动态生成，不进 session_paths。
func uploadAfterUpload(name string, p *goup.Reply, w http.ResponseWriter) *goup.Reply {
	parts := strings.SplitN(name, "/", 4)
	if len(parts) != 4 || parts[0] != "users" {
		// name 不是 "users/<login>/<sid>/" 四段：通常是 BeforeUpload 失败时 ua.token
		// 没被改写成正确形式。这种情况下 p.Code 已经被 BeforeUpload 设成 403/400 等真实错误码，
		// 不该被覆盖成"unexpected name shape"。
		if p.OK() {
			p.Code = http.StatusBadRequest
			p.Mesg = "internal: unexpected name shape"
		}
		return p
	}
	login, sid, fileName := parts[1], parts[2], parts[3]

	srcPath := filepath.Join(userDataDir(login), sid, fileName)

	if !p.OK() {
		// 失败时清理可能残留的合并产物
		os.Remove(srcPath)
		return p
	}

	uploadsDir := filepath.Join(userDataDir(login), sid, "uploads")
	act.Assert(os.MkdirAll(uploadsDir, 0755))
	dstPath := filepath.Join(uploadsDir, fileName)
	act.Assert(moveFile(srcPath, dstPath))

	// 审计日志：不写用户内容，只记元数据
	st, _ := os.Stat(dstPath)
	size := int64(0)
	if st != nil {
		size = st.Size()
	}
	uploadlog("upload", "sid", sid, "login", login, "name", fileName,
		"size", size, "md5", fileMD5(dstPath))

	p.Data = map[string]any{
		"path": dstPath,
	}
	return p
}

// validUploadName 校验上传文件名（净化后的原始文件名）。
// 规则：非空、长度 ≤255、不含路径分隔符 / 控制字符 / `..`、不以 . 开头。
// 允许任意扩展名（不再做图片白名单限制）。
func validUploadName(name string) bool {
	if name == "" || len(name) > 255 {
		return false
	}
	if strings.ContainsAny(name, "/\\") || strings.Contains(name, "..") {
		return false
	}
	if strings.HasPrefix(name, ".") {
		return false
	}
	for _, r := range name {
		if r < 0x20 || r == 0x7f {
			return false
		}
	}
	return true
}

// fileMD5 计算文件 MD5 并返回小写 hex 字符串。
func fileMD5(path string) string {
	b, err := os.ReadFile(path)
	if err != nil {
		return ""
	}
	sum := md5.Sum(b)
	return hex.EncodeToString(sum[:])
}

// moveFile 将 src 移动到 dst。若 os.Rename 因跨设备失败，则退化为 copy+remove。
func moveFile(src, dst string) error {
	if err := os.Rename(src, dst); err == nil {
		return nil
	} else if !isCrossDevice(err) {
		return err
	}
	data, err := os.ReadFile(src)
	if err != nil {
		return err
	}
	if err := os.WriteFile(dst, data, 0644); err != nil {
		return err
	}
	return os.Remove(src)
}

func isCrossDevice(err error) bool {
	if err == nil {
		return false
	}
	// 优先用 syscall.EXDEV；某些环境（如 overlayfs）退化为字符串匹配
	if errors.Is(err, syscall.EXDEV) {
		return true
	}
	return strings.Contains(err.Error(), "cross-device")
}

// handleDeleteUpload DELETE /api/uploads/{sid}?relpath=X — 删除当前 session uploads 目录下的文件。
// 鉴权与 uploadBeforeUpload 一致（requireLogin + sessionOwned），relpath 复用 resolveImagePath
// 的防穿越校验。文件不存在幂等返回成功。基于 relpath 而非扩展名，未来开放非图片上传无需改动。
func handleDeleteUpload(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	uid := arg.GetContext[uint64](a, "uid")
	sid := arg.Get[string](a, "sid")
	if !sessionOwned(uid, sid) {
		return hap.Reply(http.StatusNotFound).WithHelp("会话不存在")
	}
	relpath := arg.Get[string](a, "relpath")
	path, err := resolveImagePath(uid, sid, relpath)
	if err != nil {
		return hap.Reply(http.StatusBadRequest).WithHelp("非法文件路径")
	}
	if err := os.Remove(path); err != nil && !errors.Is(err, fs.ErrNotExist) {
		return hap.Reply(http.StatusInternalServerError).WithHelp("删除失败: %v", err)
	}
	uploadlog("delete", "sid", sid, "login", LoginOf(uid), "name", relpath)
	// 顺手清理空的 uploads 目录（目录中还有其他文件时 Remove 失败，忽略即可）
	_ = os.Remove(filepath.Dir(path))
	return hap.Reply(http.StatusOK)
}

func registerUploadsDelete() {
	hap.Register(api.New("/api/uploads/{sid}").WithHandlers(
		handler.DELETE().WithParams(
			param.New[string]("sid").IsRequired().WithHelp("会话 ID"),
			param.New[string]("relpath").IsRequired().WithHelp("uploads 目录内相对路径"),
		).WithActions(requireLogin, handleDeleteUpload).WithHelp("删除 session uploads 目录下的文件"),
	))
}
