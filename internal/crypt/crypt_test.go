package crypt

import (
	"bytes"
	"strings"
	"testing"
)

func TestSealOpenRoundTrip(t *testing.T) {
	key := DeriveKey([]byte("口令"), []byte("salt"), 1000, "test")
	if len(key) != KeyLen {
		t.Fatalf("派生密钥长度 = %d, 期望 %d", len(key), KeyLen)
	}
	plain := []byte("Artifactory 管理员口令")
	ct, nonce, err := Seal(key, plain)
	if err != nil {
		t.Fatalf("Seal 失败: %v", err)
	}
	if bytes.Equal(ct, plain) {
		t.Fatal("密文不应与明文相同")
	}
	out, err := Open(key, ct, nonce)
	if err != nil {
		t.Fatalf("Open 失败: %v", err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatalf("解密结果 = %q, 期望 %q", out, plain)
	}
}

func TestOpenDetectsTamperedCipherText(t *testing.T) {
	key := DeriveKey([]byte("口令"), []byte("salt"), 1000, "test")
	ct, nonce, err := Seal(key, []byte("机密"))
	if err != nil {
		t.Fatalf("Seal 失败: %v", err)
	}
	// 翻转密文 1 bit。
	tampered := make([]byte, len(ct))
	copy(tampered, ct)
	tampered[0] ^= 0x01
	if _, err := Open(key, tampered, nonce); err == nil {
		t.Fatal("密文被篡改 1 bit 后 Open 应报错")
	}
}

func TestOpenWithWrongPasswordFails(t *testing.T) {
	key := DeriveKey([]byte("口令"), []byte("salt"), 1000, "test")
	wrong := DeriveKey([]byte("错误口令"), []byte("salt"), 1000, "test")
	ct, nonce, err := Seal(key, []byte("机密"))
	if err != nil {
		t.Fatalf("Seal 失败: %v", err)
	}
	if _, err := Open(wrong, ct, nonce); err == nil {
		t.Fatal("错误口令派生出的密钥应无法解密")
	}
}

func TestOpenWithInvalidNonceLength(t *testing.T) {
	key := DeriveKey([]byte("口令"), []byte("salt"), 1000, "test")
	ct, nonce, err := Seal(key, []byte("机密"))
	if err != nil {
		t.Fatalf("Seal 失败: %v", err)
	}
	if _, err := Open(key, ct, nonce[:3]); err == nil {
		t.Fatal("nonce 长度非法时应报错")
	}
}

func TestOpenWithInvalidKeyLength(t *testing.T) {
	if _, err := Open([]byte("short"), []byte("ct"), make([]byte, 12)); err == nil {
		t.Fatal("密钥长度非法时应报错")
	}
}

func TestHashTokenIsDeterministic(t *testing.T) {
	const token = "0123456789abcdef"
	h1 := HashToken(token)
	h2 := HashToken(token)
	if h1 != h2 {
		t.Fatalf("HashToken 不确定: %s != %s", h1, h2)
	}
	if len(h1) != 64 {
		t.Fatalf("HashToken 长度 = %d, 期望 64", len(h1))
	}
	if h1 == token {
		t.Fatal("HashToken 不应等于原文")
	}
	if HashToken(token+"x") == h1 {
		t.Fatal("不同 token 的哈希不应相同")
	}
}

func TestEqualConstantTime(t *testing.T) {
	if !EqualConstantTime("abc", "abc") {
		t.Error("相同字符串应相等")
	}
	if EqualConstantTime("abc", "abd") {
		t.Error("不同字符串不应相等")
	}
	if EqualConstantTime("abc", "abcd") {
		t.Error("长度不同的字符串不应相等")
	}
}

func TestNewTokenIsRandom(t *testing.T) {
	a, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken 失败: %v", err)
	}
	b, err := NewToken()
	if err != nil {
		t.Fatalf("NewToken 失败: %v", err)
	}
	if a == b {
		t.Fatal("两次生成的 token 不应相同")
	}
	if len(a) != 64 {
		t.Fatalf("token 长度 = %d, 期望 64", len(a))
	}
}

func TestNewIDFormat(t *testing.T) {
	id, err := NewID("slv")
	if err != nil {
		t.Fatalf("NewID 失败: %v", err)
	}
	if !strings.HasPrefix(id, "slv_") {
		t.Fatalf("ID = %q, 期望以 slv_ 开头", id)
	}
	if len(id) != len("slv_")+IDLen {
		t.Fatalf("ID = %q, 期望长度 %d", id, len("slv_")+IDLen)
	}
}

func TestDeriveKeyIsDeterministicAndContextSeparated(t *testing.T) {
	k1 := DeriveKey([]byte("pw"), []byte("salt"), 100, "ctx-a")
	k2 := DeriveKey([]byte("pw"), []byte("salt"), 100, "ctx-a")
	k3 := DeriveKey([]byte("pw"), []byte("salt"), 100, "ctx-b")
	if !bytes.Equal(k1, k2) {
		t.Fatal("同参数派生结果应一致")
	}
	if bytes.Equal(k1, k3) {
		t.Fatal("不同 info 应派生出不同密钥")
	}
}

// TestHMACSHA256 校验会话签名用的 HMAC 原语。
func TestHMACSHA256(t *testing.T) {
	mac := hmacSHA256([]byte("key"), []byte("data"))
	if len(mac) != 32 {
		t.Fatalf("HMAC 长度 = %d, 期望 32", len(mac))
	}
	if !bytes.Equal(mac, hmacSHA256([]byte("key"), []byte("data"))) {
		t.Fatal("HMAC 应确定性一致")
	}
}
