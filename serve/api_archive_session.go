package serve

import (
	"archive/tar"
	"bufio"
	"compress/gzip"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"go.xrfang.cn/hap/v2"
	"go.xrfang.cn/hap/v2/api"
	"go.xrfang.cn/hap/v2/arg"
	"go.xrfang.cn/hap/v2/handler"
	"go.xrfang.cn/hap/v2/param"
	"go.xrfang.cn/openai"
)

var archiveSessionIDRe = regexp.MustCompile(`^[A-Za-z0-9_-]+$`)

const archiveHistoryMaxBytes = 32 * 1024 * 1024

// readArchiveHistory 只读提取指定会话的 history.jsonl，兼容打包与目录形态。
func readArchiveHistory(login, date, sid string) ([]openai.Message, error) {
	if !validArchiveDate(date) || !archiveSessionIDRe.MatchString(sid) {
		return nil, fmt.Errorf("归档参数不合法")
	}
	root := dataDir(login, nil)
	dir := filepath.Join(root, date, sid)
	if info, err := os.Stat(filepath.Join(dir, "history.jsonl")); err == nil && info.Mode().IsRegular() {
		f, err := os.Open(filepath.Join(dir, "history.jsonl"))
		if err == nil {
			defer f.Close()
			return parseArchiveHistory(f)
		}
	}
	f, err := os.Open(filepath.Join(root, date+".tar.gz"))
	if err != nil {
		return nil, err
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		return nil, err
	}
	defer gz.Close()
	tr := tar.NewReader(gz)
	want := date + "/" + sid + "/history.jsonl"
	for {
		h, err := tr.Next()
		if err == io.EOF {
			break
		}
		if err != nil {
			return nil, err
		}
		if h.Typeflag != tar.TypeReg && h.Typeflag != tar.TypeRegA {
			continue
		}
		if h.Name != want {
			continue
		}
		if h.Size > archiveHistoryMaxBytes {
			return nil, fmt.Errorf("归档会话历史过大")
		}
		return parseArchiveHistory(io.LimitReader(tr, archiveHistoryMaxBytes+1))
	}
	return nil, os.ErrNotExist
}

func parseArchiveHistory(r io.Reader) ([]openai.Message, error) {
	sc := bufio.NewScanner(r)
	sc.Buffer(make([]byte, 64*1024), 16*1024*1024)
	msgs := []openai.Message{}
	for sc.Scan() {
		line := strings.TrimSpace(sc.Text())
		if line == "" {
			continue
		}
		var m openai.Message
		if err := json.Unmarshal([]byte(line), &m); err != nil {
			return nil, fmt.Errorf("归档历史格式错误: %w", err)
		}
		msgs = append(msgs, m)
	}
	if err := sc.Err(); err != nil {
		return nil, err
	}
	return msgs, nil
}

// handleGetArchiveSession GET /api/archive/{date}/sessions/{id} - 只读查看归档对话。
func handleGetArchiveSession(a *arg.Args, w http.ResponseWriter, r *http.Request) any {
	date, sid := arg.Get[string](a, "date"), arg.Get[string](a, "id")
	login := LoginOf(arg.GetContext[uint64](a, "uid"))
	msgs, err := readArchiveHistory(login, date, sid)
	if err != nil {
		return hap.Reply(http.StatusNotFound).WithHelp("归档会话不存在或无法读取")
	}
	hms, _ := buildHistory(sid, msgs, 0, 100)
	return hap.Reply(http.StatusOK).WithData(map[string]any{"messages": hms})
}

func registerArchiveSession() {
	hap.Register(api.New("/api/archive/{date}/sessions/{id}").WithHandlers(
		handler.GET().WithParams(
			param.New[string]("date").IsRequired().WithHelp("归档日期（YYYY-MM-DD）"),
			param.New[string]("id").IsRequired().WithHelp("归档会话 ID"),
		).WithActions(requireLogin, handleGetArchiveSession).WithHelp("只读查看归档会话对话"),
	))
}
