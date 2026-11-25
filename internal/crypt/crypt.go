// Package crypt 提供本项目需要的最小密码学原语。
//
// 刻意不引入 golang.org/x/crypto，保证最终产物零额外依赖、可静态交叉编译。
package crypt

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"errors"
	"fmt"
)

// KeyLen 是派生密钥与数据加密密钥的字节长度（AES-256）。
const KeyLen = 32

// TokenLen 是 token 的随机字节长度。
const TokenLen = 32

// IDLen 是业务 ID 随机部分的十六进制字符数。
const IDLen = 12

// 错误哨兵。
var (
	// ErrInvalidKeyLen 表示密钥长度不是 32 字节。
	ErrInvalidKeyLen = errors.New("密钥长度必须为 32 字节")
	// ErrCipherText 表示密文或 nonce 非法。
	ErrCipherText = errors.New("密文或 nonce 非法")
	// ErrInvalidIterations 表示迭代次数非法。
	ErrInvalidIterations = errors.New("迭代次数必须大于 0")
)

// DeriveKey 用 PBKDF2-HMAC-SHA256 派生 32 字节密钥。
//
// info 作为上下文串追加到盐之后参与派生（等价于 HKDF 的 info 语义），
// 使同一口令在不同用途下派生出互不相同的密钥。
func DeriveKey(password, salt []byte, iterations int, info string) []byte {
	if iterations < 1 {
		iterations = 1
	}
	fullSalt := make([]byte, 0, len(salt)+len(info))
	fullSalt = append(fullSalt, salt...)
	fullSalt = append(fullSalt, info...)
	return pbkdf2SHA256(password, fullSalt, iterations, KeyLen)
}

// Seal 用 AES-256-GCM 加密 plaintext，返回密文与 nonce。
func Seal(key, plaintext []byte) (ciphertext, nonce []byte, err error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, nil, err
	}
	nonce = make([]byte, gcm.NonceSize())
	if _, err := rand.Read(nonce); err != nil {
		return nil, nil, fmt.Errorf("生成 nonce 失败: %w", err)
	}
	ciphertext = gcm.Seal(nil, nonce, plaintext, nil)
	return ciphertext, nonce, nil
}

// Open 解密 ciphertext。密文被篡改或密钥错误时返回错误。
func Open(key, ciphertext, nonce []byte) ([]byte, error) {
	gcm, err := newGCM(key)
	if err != nil {
		return nil, err
	}
	if len(nonce) != gcm.NonceSize() {
		return nil, fmt.Errorf("%w: nonce 长度应为 %d，实际 %d", ErrCipherText, gcm.NonceSize(), len(nonce))
	}
	plaintext, err := gcm.Open(nil, nonce, ciphertext, nil)
	if err != nil {
		return nil, fmt.Errorf("%w: %v", ErrCipherText, err)
	}
	return plaintext, nil
}

// RandomBytes 返回 n 字节的随机数据。
func RandomBytes(n int) ([]byte, error) {
	if n <= 0 {
		return nil, fmt.Errorf("随机字节数必须大于 0")
	}
	buf := make([]byte, n)
	if _, err := rand.Read(buf); err != nil {
		return nil, fmt.Errorf("生成随机字节失败: %w", err)
	}
	return buf, nil
}

// NewToken 生成 32 字节随机 token 的 hex 字符串（64 字符）。
func NewToken() (string, error) {
	buf := make([]byte, TokenLen)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成随机 token 失败: %w", err)
	}
	return hex.EncodeToString(buf), nil
}

// NewID 生成业务 ID：<前缀>_<12 位 hex>（架构文档 §8.6）。
func NewID(prefix string) (string, error) {
	buf := make([]byte, IDLen/2)
	if _, err := rand.Read(buf); err != nil {
		return "", fmt.Errorf("生成 ID 失败: %w", err)
	}
	return prefix + "_" + hex.EncodeToString(buf), nil
}

// HashToken 计算 token 的 SHA-256 十六进制串（用于 SQLite 存储，避免明文落库）。
func HashToken(token string) string {
	sum := sha256.Sum256([]byte(token))
	return hex.EncodeToString(sum[:])
}

// EqualConstantTime 常量时间比较两个字符串。
func EqualConstantTime(a, b string) bool {
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

// newGCM 创建 AES-256-GCM。
func newGCM(key []byte) (cipher.AEAD, error) {
	if len(key) != KeyLen {
		return nil, fmt.Errorf("%w: 实际 %d", ErrInvalidKeyLen, len(key))
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, fmt.Errorf("创建 AES 密码块失败: %w", err)
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("创建 GCM 失败: %w", err)
	}
	return gcm, nil
}

// pbkdf2SHA256 是 PBKDF2-HMAC-SHA256 的本地实现（RFC 8018 §5.2）。
func pbkdf2SHA256(password, salt []byte, iterations, keyLen int) []byte {
	if iterations < 1 {
		iterations = 1
	}
	prf := hmac.New(sha256.New, password)
	hashLen := prf.Size()
	blocks := (keyLen + hashLen - 1) / hashLen

	dk := make([]byte, 0, blocks*hashLen)
	u := make([]byte, 0, hashLen)
	var counter [4]byte

	for block := 1; block <= blocks; block++ {
		counter[0] = byte(block >> 24)
		counter[1] = byte(block >> 16)
		counter[2] = byte(block >> 8)
		counter[3] = byte(block)

		prf.Reset()
		prf.Write(salt)
		prf.Write(counter[:])
		dk = prf.Sum(dk)

		t := dk[len(dk)-hashLen:]
		u = append(u[:0], t...)
		for n := 2; n <= iterations; n++ {
			prf.Reset()
			prf.Write(u)
			u = prf.Sum(u[:0])
			for i := range u {
				t[i] ^= u[i]
			}
		}
	}
	return dk[:keyLen]
}

// hmacSHA256 计算 HMAC-SHA256（会话签名使用）。
func hmacSHA256(key, data []byte) []byte {
	mac := hmac.New(sha256.New, key)
	mac.Write(data)
	return mac.Sum(nil)
}
