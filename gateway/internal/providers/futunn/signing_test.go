package futunn

import (
	"crypto"
	"crypto/rsa"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
)

func sha256Hex(content []byte) string {
	digest := sha256.Sum256(content)
	return hex.EncodeToString(digest[:])
}
func base64Decode(value string) ([]byte, error) { return base64.StdEncoding.DecodeString(value) }
func verifyRSA(public *rsa.PublicKey, message, signature []byte) error {
	digest := sha256.Sum256(message)
	return rsa.VerifyPKCS1v15(public, crypto.SHA256, digest[:], signature)
}
