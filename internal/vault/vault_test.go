package vault

import (
	"bytes"
	"errors"
	"testing"
)

func TestEncryptDecryptRoundtrip(t *testing.T) {
	plain := bytes.Repeat([]byte("KN对象实例存储 隐私测试 "), 1000)
	enc, err := Encrypt("correct horse battery staple", plain)
	if err != nil {
		t.Fatalf("Encrypt: %v", err)
	}
	if !IsEncrypted(enc) {
		t.Fatal("encrypted data does not have magic header")
	}
	if bytes.Contains(enc, []byte("KN对象实例存储")) {
		t.Fatal("ciphertext contains plaintext")
	}
	out, err := Decrypt("correct horse battery staple", enc)
	if err != nil {
		t.Fatalf("Decrypt: %v", err)
	}
	if !bytes.Equal(out, plain) {
		t.Fatal("roundtrip mismatch")
	}
}

func TestWrongPassword(t *testing.T) {
	enc, err := Encrypt("right", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	if _, err := Decrypt("wrong", enc); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword, got %v", err)
	}
}

func TestTamperDetection(t *testing.T) {
	enc, err := Encrypt("pass", []byte("secret"))
	if err != nil {
		t.Fatal(err)
	}
	enc[len(enc)-1] ^= 0xff
	if _, err := Decrypt("pass", enc); !errors.Is(err, ErrWrongPassword) {
		t.Fatalf("expected ErrWrongPassword after tamper, got %v", err)
	}
}

func TestSaltIsRandom(t *testing.T) {
	a, err := Encrypt("pass", []byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	b, err := Encrypt("pass", []byte("same"))
	if err != nil {
		t.Fatal(err)
	}
	// header: magic(8) + salt(16) + nonce(12)
	if bytes.Equal(a[8:24], b[8:24]) {
		t.Fatal("salt should be random for each encryption")
	}
	if bytes.Equal(a, b) {
		t.Fatal("ciphertexts should differ")
	}
}

func TestCheck(t *testing.T) {
	check, err := NewCheck("pass")
	if err != nil {
		t.Fatal(err)
	}
	if !VerifyCheck("pass", check) {
		t.Fatal("VerifyCheck should accept correct password")
	}
	if VerifyCheck("bad", check) {
		t.Fatal("VerifyCheck should reject wrong password")
	}
}
