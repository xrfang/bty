package serve

import (
	"archive/zip"
	"bytes"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"time"

	"gopkg.in/yaml.v3"
)

// exportSizeLimit 导出 zip 体积软上限（50MB）：累计写入超过即中止报错，不截断。
const exportSizeLimit = 50 << 20

// skillExportEntry 是一次 skill 导出请求中的单个条目。
type skillExportEntry struct {
	Name  string `json:"name"`
	Scope string `json:"scope"` // ""=全局；非空=项目 sync_key
}

// exportZipWriter 包装 zip.Writer，累计写入量超软上限即报错（D6 硬报错，不截断）。
type exportZipWriter struct {
	zw    *zip.Writer
	total int64
}

func (w *exportZipWriter) write(name string, data []byte) error {
	if w.total+int64(len(data)) > exportSizeLimit {
		return fmt.Errorf("导出体积超过 50MB 上限（写入 %s 时中止）", name)
	}
	h := &zip.FileHeader{Name: name, Method: zip.Deflate, Modified: time.Now()}
	fw, err := w.zw.CreateHeader(h)
	if err != nil {
		return fmt.Errorf("创建 zip 条目 %s 失败: %w", name, err)
	}
	if _, err := fw.Write(data); err != nil {
		return fmt.Errorf("写入 zip 条目 %s 失败: %w", name, err)
	}
	w.total += int64(len(data))
	return nil
}

// composePrefMD 由 DB 行合成 PREF.md：YAML frontmatter 承载 name/title，正文为 body。
// 运行期字段（usage/rank/updated/source）一律不写入。与 splitPrefMD 互为逆操作。
func composePrefMD(name, title, body string) ([]byte, error) {
	fm, err := yaml.Marshal(prefFrontmatter{Name: name, Title: title})
	if err != nil {
		return nil, fmt.Errorf("pref %q frontmatter 序列化失败: %w", name, err)
	}
	var buf bytes.Buffer
	buf.WriteString("---\n")
	buf.Write(fm)
	buf.WriteString("---\n\n")
	buf.WriteString(body)
	return buf.Bytes(), nil
}

// buildPrefsZip 导出指定 pref 条目为 zip 字节流（zip 内路径 <name>/PREF.md，平铺无顶层目录）。
// 失败语义（D6）：任何条目失败立即中止返回 error，不产出文件、不预检、不跳过。
func buildPrefsZip(login string, names []string) ([]byte, error) {
	login = prefScope(login) // admin 即全局：导出归一化到 login='' 全局行
	var buf bytes.Buffer
	w := &exportZipWriter{zw: zip.NewWriter(&buf)}
	for _, name := range names {
		row := getPrefRaw(login, name)
		if row == nil || row.Title == "" { // 墓碑行视作不存在
			return nil, fmt.Errorf("pref %q 不存在", name)
		}
		md, err := composePrefMD(row.Name, row.Title, row.Body)
		if err != nil {
			return nil, err
		}
		if err := w.write(filepath.Join(name, "PREF.md"), md); err != nil {
			return nil, err
		}
	}
	if err := w.zw.Close(); err != nil {
		return nil, fmt.Errorf("关闭 zip 失败: %w", err)
	}
	return buf.Bytes(), nil
}

// buildSkillsZip 导出指定 skill 条目为 zip 字节流：目录内全部文件（SKILL.md + 附件，
// 含二进制）按原相对路径原样字节写入。zip 内路径平铺为 <name>/...（scope 不进导出物）。
// 失败语义（D6）：任何条目失败立即中止返回 error，不产出文件、不预检、不跳过。
func buildSkillsZip(entries []skillExportEntry) ([]byte, error) {
	var buf bytes.Buffer
	w := &exportZipWriter{zw: zip.NewWriter(&buf)}
	for _, e := range entries {
		dir := skillBodyDir(e.Scope, e.Name)
		if _, err := os.Stat(dir); err != nil {
			return nil, fmt.Errorf("skill %q 不存在（scope=%q）", e.Name, e.Scope)
		}
		zipDir := e.Name
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return fmt.Errorf("读取 skill %q 文件 %s 失败: %w", e.Name, path, err)
			}
			if d.IsDir() {
				return nil
			}
			rel, err := filepath.Rel(dir, path)
			if err != nil {
				return fmt.Errorf("skill %q 相对路径计算失败 %s: %w", e.Name, path, err)
			}
			data, err := os.ReadFile(path)
			if err != nil {
				return fmt.Errorf("读取 skill %q 文件 %s 失败: %w", e.Name, path, err)
			}
			return w.write(filepath.Join(zipDir, rel), data)
		})
		if err != nil {
			return nil, err
		}
	}
	if err := w.zw.Close(); err != nil {
		return nil, fmt.Errorf("关闭 zip 失败: %w", err)
	}
	return buf.Bytes(), nil
}
