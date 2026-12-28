package serve

import (
	"archive/tar"
	"compress/gzip"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"go.xrfang.cn/dbop/v2"
	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
)

// archiveDateRe 匹配归档日期目录名（YYYY-MM-DD）。
var archiveDateRe = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)

// archiveRetentionKey 是备份数据保留天数在 config 表中的键名（单位天，存实际值）。
// 取值 0 表示永久保留（默认）。
const archiveRetentionKey = "sys.backup_keep"

// archiveRetentionDays 读取备份数据保留天数；未配置、非法或负数时回退为 0（永久保留）。
func archiveRetentionDays() int {
	db := cf.DB()
	if db == nil {
		return 0
	}
	var s string
	if db.QueryRow("SELECT val FROM config WHERE key=?", archiveRetentionKey).Scan(&s) != nil {
		return 0
	}
	n, err := strconv.Atoi(strings.TrimSpace(s))
	if err != nil || n < 0 {
		return 0
	}
	return n
}

// validArchiveDate 校验日期参数（白名单，防路径穿越）。
func validArchiveDate(date string) bool {
	return archiveDateRe.MatchString(date)
}

// handleListArchive GET /api/archive - 当前用户的归档日期分组与统计。
// 空归档也返回 200 + 空 groups。
func handleListArchive(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	login := LoginOf(arg.GetContext[uint64](a, "uid"))
	groups, stat := archiveLoad(login)
	return hap.Reply(http.StatusOK).WithData(map[string]any{
		"dir":            dataDir(login, nil),
		"span_days":      stat.SpanDays,
		"days":           stat.Days,
		"sessions":       stat.Sessions,
		"bytes":          stat.Bytes,
		"retention_days": archiveRetentionDays(),
		"groups":         groups,
	})
}

// writeDayArchive 将某一天的归档以 tar.gz 附件形式写回客户端。
// 已打包（<date>.tar.gz）直接流式提供原文件，不重新打包；
// 未打包（<date>/ 目录）则按 packDateDir 的成员口径（<date>/<sid>/...）现场打包输出。
// 两者都不存在时返回 false。
func writeDayArchive(w http.ResponseWriter, r *http.Request, login, date string) bool {
	root := dataDir(login, nil)
	tarPath := filepath.Join(root, date+".tar.gz")
	if info, err := os.Stat(tarPath); err == nil && !info.IsDir() {
		w.Header().Set("Content-Disposition", `attachment; filename="`+date+`.tar.gz"`)
		w.Header().Set("Content-Type", "application/gzip")
		http.ServeFile(w, r, tarPath)
		return true
	}
	dateDir := filepath.Join(root, date)
	info, err := os.Stat(dateDir)
	if err != nil || !info.IsDir() {
		return false
	}
	w.Header().Set("Content-Disposition", `attachment; filename="`+date+`.tar.gz"`)
	w.Header().Set("Content-Type", "application/gzip")
	w.WriteHeader(http.StatusOK)
	gw := gzip.NewWriter(w)
	tw := tar.NewWriter(gw)
	err = filepath.WalkDir(dateDir, func(p string, d os.DirEntry, err error) error {
		if err != nil || d == nil || d.IsDir() {
			return err
		}
		rel, err := filepath.Rel(dateDir, p)
		if err != nil {
			return err
		}
		fi, err := d.Info()
		if err != nil {
			return err
		}
		if err := tw.WriteHeader(&tar.Header{
			Name:    filepath.ToSlash(filepath.Join(date, rel)),
			Size:    fi.Size(),
			Mode:    int64(fi.Mode()),
			ModTime: fi.ModTime(),
		}); err != nil {
			return err
		}
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		defer f.Close()
		_, err = io.Copy(tw, f)
		return err
	})
	if err == nil {
		err = tw.Close()
	}
	if err == nil {
		err = gw.Close()
	}
	if err != nil {
		chatlog("archive_download_error", "login", login, "date", date, "err", err.Error())
	}
	return true
}

// handleDownloadArchiveDay GET /api/archive/{date}/download - 下载某一天的完整归档 tar.gz。
func handleDownloadArchiveDay(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	date := arg.Get[string](a, "date")
	if !validArchiveDate(date) {
		return hap.Reply(http.StatusBadRequest).WithHelp("归档日期不合法")
	}
	login := LoginOf(arg.GetContext[uint64](a, "uid"))
	if !writeDayArchive(w, r, login, date) {
		return hap.Reply(http.StatusNotFound).WithHelp("归档日期不存在")
	}
	return nil
}

// handleSetArchiveRetention POST /api/archive/retention - 设置备份数据保留天数（仅管理员）。
func handleSetArchiveRetention(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	days := arg.Get[int](a, "days")
	if days < 0 {
		return hap.Reply(http.StatusBadRequest).WithHelp("备份数据保留天数不能为负数")
	}
	dbop.Exec(cf.DB(), `INSERT INTO config (key, val) VALUES (?, ?)
		ON CONFLICT(key) DO UPDATE SET val=excluded.val`, archiveRetentionKey, strconv.Itoa(days))
	return hap.Reply(http.StatusOK).WithData(map[string]any{"retention_days": days})
}

func registerArchive() {
	registerArchiveSession()
	hap.Register(api.New("/api/archive").WithHandlers(
		handler.GET().WithActions(requireLogin, handleListArchive).WithHelp("归档列表与统计"),
	))
	hap.Register(api.New("/api/archive/retention").WithHandlers(
		handler.POST().WithParams(
			param.New[int]("days").IsRequired().WithHelp("备份数据保留天数（单位：天，0=永久保留）"),
		).WithActions(requireAdmin, handleSetArchiveRetention).WithHelp("设置备份数据保留策略"),
	))
	hap.Register(api.New("/api/archive/{date}/download").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("date").IsRequired().WithHelp("归档日期（YYYY-MM-DD）"),
		).WithActions(requireLogin, handleDownloadArchiveDay).WithHelp("下载单日归档 tar.gz"),
	))
}
