package serve

import (
	"fmt"
	"strings"
	"unicode/utf8"
)

// skill/pref 名称与描述的长度上限；长度按字符数计，避免多字节字符被提前截断。
const (
	entryNameMaxLen = 64
	entryDescMaxLen = 200
)

// checkEntryName 校验并规整 skill/pref 名称：trim 后必须为非空合法名称
// （字母开头，仅含小写字母/数字/连字符，不允许连续连字符，末字符不能是
// 连字符；名称与目录名一致，必须可安全用作路径段），且不超过
// entryNameMaxLen 字符、不少于 3 字符。
func checkEntryName(name string) (string, error) {
	name = strings.TrimSpace(name)
	if name == "" {
		return "", fmt.Errorf("名称不能为空")
	}
	if !skillNameRe.MatchString(name) {
		return "", fmt.Errorf("名称必须以字母开头，仅含小写字母/数字/连字符，长度 3~%d，且不能以连字符结尾或包含连续连字符", entryNameMaxLen)
	}
	if utf8.RuneCountInString(name) > entryNameMaxLen {
		return "", fmt.Errorf("名称长度不能超过 %d 字符", entryNameMaxLen)
	}
	if strings.Contains(name, "--") {
		return "", fmt.Errorf("名称不能包含连续连字符")
	}
	return name, nil
}

// checkEntryDesc 校验并规整描述：trim 后不超过 entryDescMaxLen 字符，允许为空。
func checkEntryDesc(desc string) (string, error) {
	desc = strings.TrimSpace(desc)
	if utf8.RuneCountInString(desc) > entryDescMaxLen {
		return "", fmt.Errorf("描述长度不能超过 %d 字符", entryDescMaxLen)
	}
	return desc, nil
}
