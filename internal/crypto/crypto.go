// Package crypto implements the ciphers of the Brave Frontier protocol.
//
//   - Game requests and MST tables: AES-128-ECB, PKCS#7 padding, then Base64. The key is the
//     text key specific to each request type (8 or 16 characters), padded with zeros up to
//     16 bytes (behaviour of BraveFrontierJNI.encodeCStringForBase64).
//   - Discovery (/dls): AES-128-CBC, fixed key and IV, PKCS#7 padding, then Base64.
package crypto

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"encoding/base64"
	"errors"
)

// Key and IV of the discovery response (/dls), constants of the client.
var (
	dlsKey = []byte("7410958164354871")
	dlsIV  = []byte("Bfw4encrypedPass")
)

// ErrPadding reports an invalid PKCS#7 padding (wrong key or corrupted data).
var ErrPadding = errors.New("crypto: invalid PKCS#7 padding")

// keyBytes pads or truncates the text key to 16 bytes.
func keyBytes(key string) []byte {
	k := make([]byte, aes.BlockSize)
	copy(k, key)
	return k
}

func pad(data []byte) []byte {
	n := aes.BlockSize - len(data)%aes.BlockSize
	return append(append(make([]byte, 0, len(data)+n), data...), bytes.Repeat([]byte{byte(n)}, n)...)
}

func unpad(data []byte) ([]byte, error) {
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, ErrPadding
	}
	n := int(data[len(data)-1])
	if n == 0 || n > aes.BlockSize || n > len(data) {
		return nil, ErrPadding
	}
	for _, b := range data[len(data)-n:] {
		if int(b) != n {
			return nil, ErrPadding
		}
	}
	return data[:len(data)-n], nil
}

// EncryptECB encrypts with AES-128-ECB (PKCS#7) and encodes in Base64.
func EncryptECB(key string, plain []byte) string {
	block, _ := aes.NewCipher(keyBytes(key)) // 16 bytes: cannot fail
	data := pad(plain)
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Encrypt(data[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return base64.StdEncoding.EncodeToString(data)
}

// DecryptECB decodes the Base64 then decrypts with AES-128-ECB (PKCS#7).
func DecryptECB(key, b64 string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(data)%aes.BlockSize != 0 {
		return nil, ErrPadding
	}
	block, _ := aes.NewCipher(keyBytes(key))
	for i := 0; i < len(data); i += aes.BlockSize {
		block.Decrypt(data[i:i+aes.BlockSize], data[i:i+aes.BlockSize])
	}
	return unpad(data)
}

// EncryptDLS encrypts the discovery response (AES-128-CBC, fixed key and IV) in Base64.
func EncryptDLS(plain []byte) string {
	block, _ := aes.NewCipher(dlsKey)
	data := pad(plain)
	cipher.NewCBCEncrypter(block, dlsIV).CryptBlocks(data, data)
	return base64.StdEncoding.EncodeToString(data)
}

// DecryptDLS is the inverse of EncryptDLS (useful for tests and tools).
func DecryptDLS(b64 string) ([]byte, error) {
	data, err := base64.StdEncoding.DecodeString(b64)
	if err != nil {
		return nil, err
	}
	if len(data) == 0 || len(data)%aes.BlockSize != 0 {
		return nil, ErrPadding
	}
	block, _ := aes.NewCipher(dlsKey)
	cipher.NewCBCDecrypter(block, dlsIV).CryptBlocks(data, data)
	return unpad(data)
}
