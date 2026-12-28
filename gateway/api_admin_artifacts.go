package gateway

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"database/sql"
	"debug/elf"
	"encoding/hex"
	"io"
	"net/http"
	"os"
	"runtime"
	"sort"
	"time"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"

	btyinternal "bty/internal"
)

// maxArtifactBytes 制品上传大小上限（Go 静态二进制几十 MB 量级，留足余量）。
const maxArtifactBytes = 256 << 20

// elfArch 从 ELF machine 字段映射目标架构名；不支持的平台返回空串。
func elfArch(f *elf.File) string {
	switch f.Machine {
	case elf.EM_X86_64:
		return "x86_64"
	case elf.EM_AARCH64:
		return "arm64"
	}
	return ""
}

// pruneArtifacts 每 arch 只保留版本最新的 3 个制品，超出部分删除。
func pruneArtifacts(db *sql.DB) {
	rows, err := db.Query(`SELECT arch, version FROM artifacts`)
	if err != nil {
		return
	}
	defer rows.Close()
	perArch := map[string][]string{}
	for rows.Next() {
		var arch, ver string
		if rows.Scan(&arch, &ver) == nil {
			perArch[arch] = append(perArch[arch], ver)
		}
	}
	rows.Close()
	for arch, vers := range perArch {
		if len(vers) <= 3 {
			continue
		}
		sort.Slice(vers, func(i, j int) bool {
			return btyinternal.VersionRank(vers[i]) > btyinternal.VersionRank(vers[j])
		})
		for _, ver := range vers[3:] {
			db.Exec(`DELETE FROM artifacts WHERE arch=? AND version=?`, arch, ver)
		}
	}
}

// handleAdminUploadArtifact 上传 bty 制品（短授权，敏感操作）：multipart 字段 file。
// 上传即解析（ELF machine 读架构、哨兵扫描读版本），解析失败拒收。
// blob 以 gzip 形态入库，sha256 仍为原始二进制哈希。同 (version, arch) 覆盖旧制品。
func handleAdminUploadArtifact(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, true); reply != nil {
			return reply
		}
		file, _, err := r.FormFile("file")
		if err != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("缺少 multipart 字段 file")
		}
		defer file.Close()
		tmp, err := os.CreateTemp("", "bty-artifact-*")
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		defer os.Remove(tmp.Name())
		defer tmp.Close()
		hasher := sha256.New()
		gzBuf := &bytes.Buffer{}
		gz := gzip.NewWriter(gzBuf)
		total, err := io.Copy(io.MultiWriter(tmp, hasher, gz), io.LimitReader(file, maxArtifactBytes+1))
		if err != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("读取上传内容失败: " + err.Error())
		}
		if total > maxArtifactBytes {
			return hap.Reply(http.StatusRequestEntityTooLarge).WithHelp("制品超过大小上限")
		}
		if err := gz.Close(); err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		ef, err := elf.NewFile(tmp)
		if err != nil {
			return hap.Reply(http.StatusBadRequest).WithHelp("不是有效的 ELF 二进制: " + err.Error())
		}
		defer ef.Close()
		arch := elfArch(ef)
		if arch == "" {
			return hap.Reply(http.StatusBadRequest).WithHelp("不支持的架构（仅 x86_64 / arm64）")
		}
		if _, err := tmp.Seek(0, io.SeekStart); err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		version, ok := btyinternal.ScanVersionStream(tmp)
		if !ok {
			return hap.Reply(http.StatusBadRequest).WithHelp("未找到版本哨兵，非 bty 二进制")
		}
		sha := hex.EncodeToString(hasher.Sum(nil))
		if _, err := db.Exec(`INSERT INTO artifacts(version, arch, sha256, blob, created) VALUES(?,?,?,?,?)
			ON CONFLICT(version, arch) DO UPDATE SET sha256=excluded.sha256, blob=excluded.blob, created=excluded.created`,
			version, arch, sha, gzBuf.Bytes(), time.Now().Unix()); err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		pruneArtifacts(db)
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"version": version,
			"arch":    arch,
			"sha256":  sha,
			"size":    total,
		})
	}
}

// handleAdminArtifactList 列出已上传制品的元信息（不含 blob，长授权）。
func handleAdminArtifactList(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, false); reply != nil {
			return reply
		}
		rows, err := db.Query(`SELECT version, arch, sha256, length(blob), created FROM artifacts ORDER BY created DESC`)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		defer rows.Close()
		items := []map[string]any{}
		for rows.Next() {
			var version, arch, sha string
			var size, created int64
			if err := rows.Scan(&version, &arch, &sha, &size, &created); err != nil {
				return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
			}
			items = append(items, map[string]any{
				"version": version, "arch": arch, "sha256": sha, "size": size, "created": created,
			})
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{
			"artifacts": items,
			"self":      btyinternal.Version(),
			"arch":      goArchName(),
		})
	}
}

// goArchName 把当前编译目标 GOARCH 映射为制品库使用的架构名。
func goArchName() string {
	if runtime.GOARCH == "amd64" {
		return "x86_64"
	}
	return runtime.GOARCH
}

// handleAdminArtifactApply 自升级（长授权）：校验目标制品架构与 gateway 一致，
// 从库读出 gzip blob 解压。安装前用新二进制的 schema 检查命令比对库结构：
// 无差异 → 原子替换自身并延迟重启 gateway unit；
// 有差异 → 不安装，写出人工升级说明目录并返回 manual_required（gateway 侧无 LLM 可用）。
func handleAdminArtifactApply(db *sql.DB, workDir string) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, false); reply != nil {
			return reply
		}
		version := arg.Get[string](a, "version")
		arch := arg.Get[string](a, "arch")
		if arch != goArchName() {
			return hap.Reply(http.StatusBadRequest).WithHelp("制品架构与 gateway 运行架构不一致")
		}
		var sha string
		var blob []byte
		err := db.QueryRow(`SELECT sha256, blob FROM artifacts WHERE version=? AND arch=?`, version, arch).
			Scan(&sha, &blob)
		if err == sql.ErrNoRows {
			return hap.Reply(http.StatusNotFound).WithHelp("制品不存在")
		}
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		zr, err := gzip.NewReader(bytes.NewReader(blob))
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp("制品解压失败: " + err.Error())
		}
		raw, err := io.ReadAll(zr)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp("制品解压失败: " + err.Error())
		}
		// gateway 无动态 DB 升级，升级前 schema 门按 Changed() 判据：任何差异都
		// 需人工迁移，生成人工升级说明目录后返回 manual_required。
		probe, err := btyinternal.ProbeSchema(raw, "gateway", workDir)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp("升级前数据库结构检查失败: " + err.Error())
		}
		// gateway 无动态 DB 升级：任何差异（Changed）都需人工迁移，进入人工升级说明流程
		if probe.Changed() {
			dir, err := writeManualUpgrade(db, workDir, version, probe)
			if err != nil {
				return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
			}
			return hap.Reply(http.StatusOK).WithData(map[string]any{
				"version":         version,
				"arch":            arch,
				"manual_required": true,
				"dir":             dir,
				"files": map[string]string{
					manualUpgradeOldDDLFile: "迁移前现有库的结构 DDL 导出",
					manualUpgradeDDLFile:    "新版内置 DDL，迁移后的库结构须与之一致",
					manualUpgradeDiffFile:   "现有库相对新版 DDL 的结构差异清单",
				},
				"hint": "请对照 " +
					manualUpgradeOldDDLFile + " 与 " + manualUpgradeDDLFile +
					"，参考 " + manualUpgradeDiffFile + " 完成数据库迁移，然后重新发起同一版本的安装；结构一致时直接安装并重启。",
			})
		}
		if msg := btyinternal.InstallBinary(raw, sha, btyinternal.GatewayService, time.Second); msg != "" {
			return hap.Reply(http.StatusInternalServerError).WithHelp(msg)
		}
		return hap.Reply(http.StatusOK).WithData(map[string]any{"version": version, "arch": arch})
	}
}

// handleAdminArtifactDelete 删除指定 (version, arch) 的制品（长授权）。
func handleAdminArtifactDelete(db *sql.DB) func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	return func(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
		if reply := requireAdmin(r, false); reply != nil {
			return reply
		}
		version := arg.Get[string](a, "version")
		arch := arg.Get[string](a, "arch")
		res, err := db.Exec(`DELETE FROM artifacts WHERE version=? AND arch=?`, version, arch)
		if err != nil {
			return hap.Reply(http.StatusInternalServerError).WithHelp(err.Error())
		}
		if n, _ := res.RowsAffected(); n == 0 {
			return hap.Reply(http.StatusNotFound).WithHelp("制品不存在")
		}
		return hap.Reply(http.StatusOK)
	}
}

// apiAdminArtifacts 注册管理面制品 API 路由。workDir 供安装前的数据库结构检查使用。
func apiAdminArtifacts(db *sql.DB, workDir string) {
	hap.Register(api.New("/api/admin/artifacts").WithHandlers(
		handler.GET().WithActions(handleAdminArtifactList(db)).WithHelp("列出已入库制品元信息（长授权，含 gateway 自身版本与架构）"),
		handler.POST().WithActions(handleAdminUploadArtifact(db)).WithHelp("上传 bty 制品（短授权，multipart 字段 file，上传即解析）"),
		handler.DELETE().WithParams(
			param.New[string]("version").IsRequired().WithHelp("要删除的制品版本"),
			param.New[string]("arch").IsRequired().WithHelp("要删除的制品架构"),
		).WithActions(handleAdminArtifactDelete(db)).WithHelp("删除指定制品（长授权）"),
	))
	hap.Register(api.New("/api/admin/artifacts/apply").WithHandlers(
		handler.POST().WithParams(
			param.New[string]("version").IsRequired().WithHelp("要安装的制品版本"),
			param.New[string]("arch").IsRequired().WithHelp("制品架构（须与本机一致）"),
		).WithActions(handleAdminArtifactApply(db, workDir)).WithHelp("安装制品自升级 gateway（长授权，架构须与本机一致；有库结构差异时只输出人工升级说明）"),
	))
}
