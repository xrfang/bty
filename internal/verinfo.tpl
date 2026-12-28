// Package internal 提供 bty 二进制的版本信息。
//
// Version 字符串在构建时由 Makefile --setver target 从本模板注入，
// 存储格式为 "bty-version:{VERSION}\x00"（如 "bty-version:2612.0.1\x00"），
// 带前缀与 NUL 结尾，使外部工具可直接扫描二进制字节提取版本（不启动程序）。
// 展示用途一律通过 Version() 取去前缀后的形式。
//
// 版本号为三段 semver 风格 MAJOR.MINOR.PATCH：MAJOR=最近 tag 的 YYMM，
// MINOR=tag 的次段（缺省 0），PATCH=tag 之后的提交数；无 tag 时 MAJOR=MINOR=0。
// 短 hash 单独存放（bty-hash: 哨兵），不进版本号。
//
// internal 包的存在是为了让 serve/gateway 等下游包能读取版本，
// 同时把它们和 version 数据的具体来源（Makefile 注入的 const）脱钩。
package internal

import "strings"

// versionPrefix 是嵌入二进制的版本字符串前缀（扫描哨兵）。
const versionPrefix = "bty-version:"

// hashPrefix 是嵌入二进制的短 hash 前缀（扫描哨兵）。
const hashPrefix = "bty-hash:"

// version 是 bty 二进制的版本字符串（如 "bty-version:2612.0.1\x00"）。
// 占位符 {VERSION} 由 Makefile --setver 替换为真实值。
const version = "bty-version:{VERSION}\x00"

// hash 是 bty 二进制的短 hash（如 "bty-hash:abcdefg\x00"）。
// 占位符 {HASH} 由 Makefile --setver 替换为真实值。
const hash = "bty-hash:{HASH}\x00"

// Version 返回去前缀后的完整版本（如 "2612.0.1"）。
func Version() string {
	return strings.TrimPrefix(strings.TrimRight(version, "\x00"), versionPrefix)
}

// DisplayVersion 返回页签展示用版本：裁掉末尾为 0 的段，中间的 0 保留
// （如 "2612.0.0"→"2612"、"2612.1.0"→"2612.1"、"2612.0.5"→"2612.0.5"）。
func DisplayVersion() string {
	v := Version()
	if i := strings.IndexByte(v, '+'); i >= 0 {
		v = v[:i]
	}
	parts := strings.Split(v, ".")
	for len(parts) > 1 && parts[len(parts)-1] == "0" {
		parts = parts[:len(parts)-1]
	}
	return strings.Join(parts, ".")
}

// Hash 返回去前缀后的短 hash（如 "abcdefg"）。
func Hash() string {
	return strings.TrimPrefix(strings.TrimRight(hash, "\x00"), hashPrefix)
}

// VersionWithHash 返回带短 hash 的展示用版本（如 "2612.0.1 (abcdefg)"），
// 用于 CLI -v 输出等需要 git hash 便于 debug 的场景。
func VersionWithHash() string {
	h := Hash()
	if h == "" {
		return Version()
	}
	return Version() + " (" + h + ")"
}
