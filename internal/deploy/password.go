package deploy

import (
	"crypto/rand"

	"github.com/openwall/yescrypt-go"
)

const cryptAlphabet = "./0123456789ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz"

// hashPassword returns a yescrypt hash in the crypt(3) format /etc/shadow uses, with
// libxcrypt's default cost.
func hashPassword(password string) (string, error) {
	// 20 characters decode to exactly 15 bytes; other lengths leave bits that must be zero.
	salt := make([]byte, 20)
	rand.Read(salt)
	for i, b := range salt {
		salt[i] = cryptAlphabet[b%64]
	}
	hash, err := yescrypt.Hash([]byte(password), append([]byte("$y$j9T$"), salt...))
	return string(hash), err
}
