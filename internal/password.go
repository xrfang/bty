package internal

import (
	"crypto/rand"
	"io"

	"go.xrfang.cn/act"
	"golang.org/x/crypto/bcrypt"
)

const bcryptCost = 12

// HashPassword 用 bcrypt 哈希明文密码。
func HashPassword(pwd string) string {
	h, err := bcrypt.GenerateFromPassword([]byte(pwd), bcryptCost)
	act.Assert(err)
	return string(h)
}

// VerifyPassword 校验明文密码是否与 bcrypt 哈希匹配。
func VerifyPassword(hashed, pwd string) bool {
	err := bcrypt.CompareHashAndPassword([]byte(hashed), []byte(pwd))
	return err == nil
}

// GenPassword 生成长度 length 的随机密码（字母+数字）。
func GenPassword(length int) string {
	chars := "0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"
	buf := make([]byte, length)
	act.Ensure(io.ReadFull(rand.Reader, buf))
	for i, b := range buf {
		buf[i] = chars[int(b)%len(chars)]
	}
	return string(buf)
}
