package serve

import (
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"
	"unicode/utf8"

	"go.xrfang.cn/openai"
	"go.xrfang.cn/openai/tool"
)

// loadSkillArgs 是 skill_load 工具的入参（不含 session 标识，会话去重由闭包内部完成）。
type loadSkillArgs struct {
	Name string `json:"name"`
	File string `json:"file"`
}

const (
	maxAttachmentBytes = 64 * 1024
	maxAttachments     = 100
)

// newLoadSkillTool 构造 skill_load 工具：不传 file 时装载主体及附件清单；
// 传 file 时仅读取附件，不计数、不写装载索引。
func newLoadSkillTool(login, workdir, sid string) *tool.Tool {
	return tool.New("skill_load", "读取 skill：不传 file 时返回 SKILL.md 正文及扁平附件 files 清单，并在下次切换后注入完整响应；传 file 时仅读取清单中的附件，不计数、不注入。精确匹配 skill 名与附件名，不允许路径。").
		Params(
			tool.String("name").Desc("skill 名称").Required(),
			tool.String("file").Desc("附件纯文件名（不属于 SKILL.md，不允许路径）；省略时装载主体"),
		).Func(func(a loadSkillArgs) ([]openai.ContentPart, error) {
		if a.Name == "" {
			return loadErr("invalid", "name 不能为空"), nil
		}
		if a.File != "" && !validSkillAttachmentName(a.File) {
			return loadErr("invalid", "file 必须为附件纯文件名，不允许路径或 SKILL.md"), nil
		}
		// 先查项目分区，再查全局；正文以 FS 为准（索引存在但 FS 缺失视为不存在）。
		for _, scope := range []string{workdir, ""} {
			it := getSkillIn(scope, a.Name)
			if it == nil || it.Body == "" {
				continue
			}
			files, err := listSkillAttachmentsChecked(skillBodyDir(scope, a.Name))
			if err != nil {
				chatlog("skill attachments list failed", "sid", sid, "skill", a.Name, "err", err.Error())
				if errors.Is(err, errTooManyAttachments) {
					return loadErr("invalid", "skill "+a.Name+" 无法装载："+err.Error()), nil
				}
				return loadErr("internal", "系统内部错误：skill 附件清单读取失败，请把此故障告知用户（细节见服务端日志）。"), nil
			}
			if a.File != "" {
				if !slices.Contains(files, a.File) {
					return loadErr("not_found", "skill "+a.Name+" 的附件 "+a.File+" 不存在"), nil
				}
				result, err := readSkillAttachment(skillBodyDir(scope, a.Name), a.File)
				if err != nil {
					chatlog("skill attachment read failed", "sid", sid, "skill", a.Name, "file", a.File, "err", err.Error())
					if errors.Is(err, os.ErrNotExist) {
						return loadErr("not_found", "skill "+a.Name+" 的附件 "+a.File+" 不存在"), nil
					}
					if errors.Is(err, errBinaryAttachment) {
						return loadErr("invalid", "附件为二进制文件，无法以文本读取"), nil
					}
					return loadErr("internal", "系统内部错误：skill 附件读取失败，请把此故障告知用户（细节见服务端日志）。"), nil
				}
				out := skillLoadedMap(result.Content, files)
				out["loaded"] = false
				if result.Truncated {
					out["truncated"], out["size"] = true, result.Size
				}
				return loadJSON(out), nil
			}
			if q := bumpOnce(sid, "skill", a.Name, it.Usage, func() { bumpSkillUsage(scope, a.Name) }); q {
				return loadQuotaErr(), nil
			}
			if err := appendIdxEntry(login, sid, "skill", a.Name); err != nil {
				chatlog("pref_skill.idx append failed", "sid", sid, "skill", a.Name, "err", err.Error())
				return loadInternalErr("skill", a.Name), nil
			}
			out := skillLoadedMap(it.Body, files)
			out["message"] = "skill " + a.Name + " 的正文已随本次工具返回提供，将在下次切换后进入系统提示词。"
			return loadJSON(out), nil
		}
		return loadNotFound("skill", a.Name, prefExists(a.Name)), nil
	})
}

// validSkillAttachmentName 只允许根目录下的普通文件名。
func validSkillAttachmentName(name string) bool {
	return name != "" && len(name) <= 128 && strings.TrimSpace(name) == name &&
		!strings.EqualFold(name, "SKILL.md") && name != "." && name != ".." &&
		!strings.ContainsAny(name, "/\\\x00") && filepath.Base(name) == name &&
		strings.IndexFunc(name, func(r rune) bool { return r < 0x20 || r == 0x7f }) < 0
}

// listSkillAttachments 保留旧调用契约；详细读取使用 listSkillAttachmentsChecked。
func listSkillAttachments(dir string) []string {
	files, _ := listSkillAttachmentsChecked(dir)
	return files
}

// listSkillAttachmentsChecked 返回排序后的根目录附件清单，排除主体、目录和符号链接。
// 合格附件数超过 maxAttachments 时返回错误（不截断、不隐瞒）。
func listSkillAttachmentsChecked(dir string) ([]string, error) {
	entries, err := os.ReadDir(dir)
	if err != nil {
		if os.IsNotExist(err) {
			return []string{}, nil
		}
		return nil, err
	}
	files := []string{}
	for _, entry := range entries {
		// 过滤条件与读取白名单同源，避免出现「清单列出但读不到」的条目。
		if !validSkillAttachmentName(entry.Name()) || entry.IsDir() || entry.Type()&os.ModeSymlink != 0 {
			continue
		}
		info, err := entry.Info()
		if err != nil {
			return nil, err
		}
		if info.Mode().IsRegular() {
			files = append(files, entry.Name())
		}
	}
	if len(files) > maxAttachments {
		return nil, fmt.Errorf("%w：共 %d 个，超过上限 %d", errTooManyAttachments, len(files), maxAttachments)
	}
	slices.Sort(files)
	return files, nil
}

var errBinaryAttachment = errors.New("binary attachment")

var errTooManyAttachments = errors.New("附件数量超限")

type skillAttachmentResult struct {
	Content   string
	Size      int
	Truncated bool
}

// readSkillAttachment 读取附件；调用方先校验扁平白名单，打开时拒绝符号链接。
func readSkillAttachment(dir, name string) (skillAttachmentResult, error) {
	var result skillAttachmentResult
	if !validSkillAttachmentName(name) {
		return result, os.ErrNotExist
	}
	f, err := os.OpenFile(filepath.Join(dir, name), os.O_RDONLY|syscall.O_NOFOLLOW, 0)
	if err != nil {
		return result, err
	}
	defer f.Close()
	info, err := f.Stat()
	if err != nil {
		return result, err
	}
	if !info.Mode().IsRegular() {
		return result, os.ErrNotExist
	}
	result.Size = int(info.Size())
	data, err := io.ReadAll(io.LimitReader(f, maxAttachmentBytes+1))
	if err != nil {
		return result, err
	}
	if len(data) > maxAttachmentBytes {
		data = data[:maxAttachmentBytes]
		result.Truncated = true
		// 截断处可能落在多字节字符中，去掉不完整尾字节。
		for !utf8.Valid(data) && len(data) > 0 {
			data = data[:len(data)-1]
		}
	}
	if !utf8.Valid(data) || hasBinaryControlBytes(data) {
		return result, errBinaryAttachment
	}
	result.Content = string(data)
	return result, nil
}

// hasBinaryControlBytes 判定 NUL 与除 \t/\n/\r 以外的 C0 控制字符。
func hasBinaryControlBytes(data []byte) bool {
	for _, b := range data {
		if b == 0x00 || (b < 0x20 && b != '\t' && b != '\n' && b != '\r') {
			return true
		}
	}
	return false
}

func skillLoadedMap(body string, files []string) map[string]any {
	return map[string]any{"ok": true, "loaded": true, "content": body, "files": files}
}
