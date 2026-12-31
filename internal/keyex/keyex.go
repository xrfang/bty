// Package keyex 封装 ECDH X25519 密钥协商与基于 HKDF+AES-GCM 的加密辅助。
// 供 Gateway 和 Agent 的注册流程共用。
package keyex

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/ecdh"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"io"

	"go.xrfang.cn/act"
	"golang.org/x/crypto/hkdf"
)

const registerInfo = "bty-register-v1"

// Pair 保存一次 ECDH 握手的本地密钥对。
type Pair struct {
	Private *ecdh.PrivateKey
	Public  *ecdh.PublicKey
}

// Generate 生成新的 X25519 临时密钥对。
func Generate() (p *Pair, err error) {
	defer act.Catch(&err)
	priv := act.Ensure(ecdh.X25519().GenerateKey(rand.Reader)).Get[*ecdh.PrivateKey](0)
	return &Pair{Private: priv, Public: priv.PublicKey()}, nil
}

// SharedSecret 用本地私钥与对方公钥计算共享密钥原始字节。
func (p *Pair) SharedSecret(peerPub []byte) (secret []byte, err error) {
	defer act.Catch(&err)
	pub := act.Ensure(ecdh.X25519().NewPublicKey(peerPub)).Get[*ecdh.PublicKey](0)
	return p.Private.ECDH(pub)
}

// DeriveKey 用 HKDF-SHA256 从共享密钥派生 32 字节会话密钥。
func DeriveKey(sharedSecret []byte) (key []byte, err error) {
	defer act.Catch(&err)
	reader := hkdf.New(sha256.New, sharedSecret, nil, []byte(registerInfo))
	key = make([]byte, 32)
	act.Ensure(io.ReadFull(reader, key))
	return key, nil
}

// Encrypt 用 AES-256-GCM 加密明文，返回 nonce||ciphertext。
func Encrypt(key, plaintext []byte) (out []byte, err error) {
	defer act.Catch(&err)
	block := act.Ensure(aes.NewCipher(key)).Get[cipher.Block](0)
	gcm := act.Ensure(cipher.NewGCM(block)).Get[cipher.AEAD](0)
	nonce := make([]byte, gcm.NonceSize())
	act.Ensure(io.ReadFull(rand.Reader, nonce))
	return gcm.Seal(nonce, nonce, plaintext, nil), nil
}

// Decrypt 解密 Encrypt 生成的密文。
func Decrypt(key, ciphertext []byte) (out []byte, err error) {
	defer act.Catch(&err)
	block := act.Ensure(aes.NewCipher(key)).Get[cipher.Block](0)
	gcm := act.Ensure(cipher.NewGCM(block)).Get[cipher.AEAD](0)
	nonceSize := gcm.NonceSize()
	if len(ciphertext) < nonceSize {
		return nil, errors.New("ciphertext too short")
	}
	nonce, ct := ciphertext[:nonceSize], ciphertext[nonceSize:]
	return gcm.Open(nil, nonce, ct, nil)
}

// HashAPIKey 计算 apikey 的存储哈希（SHA-256 hex）。
func HashAPIKey(apiKey string) string {
	sum := sha256.Sum256([]byte(apiKey))
	return hex.EncodeToString(sum[:])
}

// GenerateAPIKey 生成随机 apikey，返回 32 字节 base64 URL-safe 字符串。
func GenerateAPIKey() (s string, err error) {
	defer act.Catch(&err)
	b := make([]byte, 32)
	act.Ensure(io.ReadFull(rand.Reader, b))
	return base64.RawURLEncoding.EncodeToString(b), nil
}

// GenerateExternalAPIKey 生成外部 agent 的 apikey，返回 "bty-" 前缀加 32 位小写十六进制字符串。
func GenerateExternalAPIKey() (s string, err error) {
	defer act.Catch(&err)
	b := make([]byte, 16)
	act.Ensure(io.ReadFull(rand.Reader, b))
	return "bty-" + hex.EncodeToString(b), nil
}
