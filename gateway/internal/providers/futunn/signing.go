package futunn

import (
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"strings"
	"time"

	"github.com/justyycrazy/tapehub/gateway/internal/domain"
)

const nonceAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789_-"

// nonceLength 是 X-Nonce 的字符数。
const nonceLength = 32

func loadSigningKey(path string) (any, error) {
	content, err := os.ReadFile(path) //nolint:gosec // 私钥路径由部署管理员显式配置，进程只读取该文件。
	if err != nil {
		return nil, keyConfigError()
	}
	block, _ := pem.Decode(content)
	if block == nil || block.Headers["Proc-Type"] == "4,ENCRYPTED" {
		return nil, keyConfigError()
	}
	var key any
	if block.Type == "RSA PRIVATE KEY" {
		key, err = x509.ParsePKCS1PrivateKey(block.Bytes)
	} else {
		key, err = x509.ParsePKCS8PrivateKey(block.Bytes)
	}
	if err != nil {
		return nil, keyConfigError()
	}
	switch key.(type) {
	case *rsa.PrivateKey, ed25519.PrivateKey:
		return key, nil
	default:
		return nil, keyConfigError()
	}
}

func keyConfigError() error {
	return domain.NewError(domain.CodeProviderNotImplemented, "futunn private key is missing, unreadable, encrypted, or unsupported.", map[string]any{"provider": "futunn", "setting": "TAPEHUB_FUTUNN_PRIVATE_KEY_PATH"})
}

func sign(message []byte, key any) ([]byte, error) {
	switch typed := key.(type) {
	case ed25519.PrivateKey:
		return ed25519.Sign(typed, message), nil
	case *rsa.PrivateKey:
		digest := sha256.Sum256(message)
		return rsa.SignPKCS1v15(rand.Reader, typed, crypto.SHA256, digest[:])
	default:
		return nil, keyConfigError()
	}
}

func signedHeaders(appKey string, key any, method, path, query string, body []byte, now time.Time, nonce string) (map[string]string, error) {
	timestamp := fmt.Sprintf("%d", now.UnixMilli())
	bodyPart := ""
	if len(body) > 0 {
		digest := sha256.Sum256(body)
		bodyPart = fmt.Sprintf("%x", digest)
	}
	message := []byte(strings.Join([]string{timestamp, strings.ToUpper(method), path, query, bodyPart}, "\n"))
	signature, err := sign(message, key)
	if err != nil {
		return nil, err
	}
	return map[string]string{"X-Api-Key": appKey, "Authorization": base64.StdEncoding.EncodeToString(signature), "X-Timestamp": timestamp, "X-Nonce": nonce, "Content-Type": "application/json"}, nil
}

func randomNonce() (string, error) {
	result := make([]byte, nonceLength)
	for index := range result {
		value, err := rand.Int(rand.Reader, big.NewInt(int64(len(nonceAlphabet))))
		if err != nil {
			return "", err
		}
		result[index] = nonceAlphabet[value.Int64()]
	}
	return string(result), nil
}
