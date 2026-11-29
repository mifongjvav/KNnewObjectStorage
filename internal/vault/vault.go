package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"fmt"

	"golang.org/x/crypto/scrypt"
)

const (
	magic     = "KNVAULT1"
	saltSize  = 16
	nonceSize = 12
	keySize   = 32

	// scrypt 参数：约 32MB 内存、100ms 左右的派生时间。
	scryptN = 1 << 15
	scryptR = 8
	scryptP = 1
)

var (
	ErrWrongPassword = errors.New("密码错误或文件已损坏")
	ErrNotEncrypted  = errors.New("不是本应用的加密文件")
	ErrEmptyPassword = errors.New("密码不能为空")
)

// IsEncrypted 判断数据是否为本应用的加密格式。
func IsEncrypted(data []byte) bool {
	return len(data) >= len(magic) && string(data[:len(magic)]) == magic
}

func deriveKey(password string, salt []byte) ([]byte, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	return scrypt.Key([]byte(password), salt, scryptN, scryptR, scryptP, keySize)
}

// Encrypt 使用 AES-256-GCM 加密数据。
// 格式: "KNVAULT1" | salt(16) | nonce(12) | ciphertext+tag
// salt 与 nonce 同时作为 GCM 的附加认证数据，防止被篡改。
func Encrypt(password string, plaintext []byte) ([]byte, error) {
	if password == "" {
		return nil, ErrEmptyPassword
	}
	salt := make([]byte, saltSize)
	if _, err := rand.Read(salt); err != nil {
		return nil, fmt.Errorf("生成随机盐失败: %w", err)
	}
	key, err := deriveKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	nonce := make([]byte, nonceSize)
	if _, err := rand.Read(nonce); err != nil {
		return nil, fmt.Errorf("生成随机 nonce 失败: %w", err)
	}
	header := make([]byte, 0, len(magic)+saltSize+nonceSize)
	header = append(header, magic...)
	header = append(header, salt...)
	header = append(header, nonce...)
	ciphertext := gcm.Seal(nil, nonce, plaintext, header)
	out := make([]byte, 0, len(header)+len(ciphertext))
	out = append(out, header...)
	out = append(out, ciphertext...)
	return out, nil
}

// Decrypt 解密本应用生成的数据。
func Decrypt(password string, data []byte) ([]byte, error) {
	if !IsEncrypted(data) {
		return nil, ErrNotEncrypted
	}
	headerLen := len(magic) + saltSize + nonceSize
	if len(data) < headerLen+16 {
		return nil, ErrWrongPassword
	}
	header := data[:headerLen]
	salt := header[len(magic) : len(magic)+saltSize]
	nonce := header[len(magic)+saltSize : headerLen]
	key, err := deriveKey(password, salt)
	if err != nil {
		return nil, err
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, err
	}
	plain, err := gcm.Open(nil, nonce, data[headerLen:], header)
	if err != nil {
		return nil, ErrWrongPassword
	}
	return plain, nil
}

// NewCheck 生成密码校验值，用于下次启动时确认输入的密码。
func NewCheck(password string) (string, error) {
	enc, err := Encrypt(password, []byte("knos-vault-check-v1"))
	if err != nil {
		return "", err
	}
	return base64.StdEncoding.EncodeToString(enc), nil
}

// VerifyCheck 校验密码是否与保存的校验值一致。
func VerifyCheck(password, check string) bool {
	if check == "" {
		return false
	}
	raw, err := base64.StdEncoding.DecodeString(check)
	if err != nil {
		return false
	}
	plain, err := Decrypt(password, raw)
	if err != nil {
		return false
	}
	return subtle.ConstantTimeCompare(plain, []byte("knos-vault-check-v1")) == 1
}
