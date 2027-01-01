package internal

import (
	"bytes"
	"io"
	"strings"
)

// scanVersionBytes 在字节切片中扫描嵌入的版本哨兵，返回展示用版本号。
// 未找到时返回 ("", false)。哨兵格式见 version.go 顶部说明。
// 链接器会把字符串常量合并，裸前缀 "bty-version:" 可能单独出现在
// 无 NUL 终止的位置，因此对每处候选做格式校验，取第一个合法者。
func scanVersionBytes(data []byte) (string, bool) {
	prefix := []byte(versionPrefix)
	rest := data
	for {
		idx := bytes.Index(rest, prefix)
		if idx < 0 {
			return "", false
		}
		rest = rest[idx+len(prefix):]
		end := bytes.IndexByte(rest, 0)
		if end < 0 {
			// 无 NUL 终止的裸前缀不可信，跳过继续找下一处
			continue
		}
		if end > 64 {
			continue
		}
		ver := string(rest[:end])
		if VersionRank(ver) > 0 {
			return ver, true
		}
	}
}

// ScanVersion 从二进制字节流中扫描嵌入的版本哨兵。
func ScanVersion(data []byte) (string, bool) {
	return scanVersionBytes(data)
}

// ScanVersionStream 在 r 上流式扫描版本哨兵，避免把整个二进制载入内存。
func ScanVersionStream(r io.Reader) (string, bool) {
	prefix := []byte(versionPrefix)
	// 跨块保留尾部：前缀长度 + 最长版本号 + NUL
	keep := len(prefix) + 65
	var carry []byte
	buf := make([]byte, 64<<10)
	for {
		n, err := r.Read(buf)
		if n > 0 {
			data := append(carry, buf[:n]...)
			if ver, ok := scanVersionBytes(data); ok {
				return ver, true
			}
			if len(data) > keep {
				carry = append(carry[:0], data[len(data)-keep:]...)
			} else {
				carry = data
			}
		}
		if err != nil {
			return "", false
		}
	}
}

// VersionRank 返回版本号的可比较序数值，数值越大表示版本越新。
// 新格式为三段 semver 风格 "MAJOR.MINOR.PATCH"（可带 "+hash" 后缀，忽略），
// rank = MAJOR*1_000_000 + MINOR*1_000 + PATCH。
// 兼容旧格式 "V<num>.<hash>"：带 V 前缀时 rank = <num>。
// 无法解析的版本返回 0。
func VersionRank(v string) int {
	if strings.HasPrefix(v, "V") {
		// 旧格式 V<num>.<hash>
		rest := v[1:]
		before, _, ok := strings.Cut(rest, ".")
		if !ok {
			return 0
		}
		n := 0
		for _, c := range before {
			if c < '0' || c > '9' {
				return 0
			}
			n = n*10 + int(c-'0')
		}
		return n
	}
	// 新格式 MAJOR.MINOR.PATCH[+hash]
	core := v
	if i := strings.IndexByte(core, '+'); i >= 0 {
		core = core[:i]
	}
	parts := strings.Split(core, ".")
	if len(parts) != 3 {
		return 0
	}
	var nums [3]int
	for i, p := range parts {
		if p == "" {
			return 0
		}
		for _, c := range p {
			if c < '0' || c > '9' {
				return 0
			}
			nums[i] = nums[i]*10 + int(c-'0')
		}
	}
	return nums[0]*1_000_000 + nums[1]*1_000 + nums[2]
}
