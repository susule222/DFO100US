// Package webauth implements the US100 HTTP/RSA session key endpoint
// (/GetPCSessionKey.php) and OpenSSLRSA-compatible PKCS#1 v1.5 chunked cipher.
package webauth

import (
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/pem"
	"fmt"
)

const DefaultRSAKeyBits = 2048

// KeyPair wraps an RSA private/public key with US100 OpenSSLRSA block chunking
// (RSA_size - 11 bytes per PKCS#1 v1.5 plaintext block).
type KeyPair struct {
	Private *rsa.PrivateKey
}

// GenerateKeyPair creates a fresh 2048-bit RSA key pair (or custom >=1024-bit size).
func GenerateKeyPair(bits int) (*KeyPair, error) {
	if bits == 0 {
		bits = DefaultRSAKeyBits
	}
	if bits < 1024 {
		return nil, fmt.Errorf("RSA key bits %d too small", bits)
	}
	priv, err := rsa.GenerateKey(rand.Reader, bits)
	if err != nil {
		return nil, fmt.Errorf("generate RSA key: %w", err)
	}
	return &KeyPair{Private: priv}, nil
}

// MaxEncryptBlockSize returns RSA_size(key) - 11, matching OpenSSLRSA PKCS#1 v1.5 chunking.
func (kp *KeyPair) MaxEncryptBlockSize() int {
	return kp.Private.Size() - 11
}

// EncryptPKCS1v15Chunked encrypts arbitrarily sized plaintext into concatenated
// PKCS#1 v1.5 blocks of RSA_size bytes each.
func (kp *KeyPair) EncryptPKCS1v15Chunked(plain []byte) ([]byte, error) {
	chunk := kp.MaxEncryptBlockSize()
	if chunk <= 0 {
		return nil, fmt.Errorf("invalid RSA modulus size")
	}
	if len(plain) == 0 {
		return rsa.EncryptPKCS1v15(rand.Reader, &kp.Private.PublicKey, nil)
	}
	out := make([]byte, 0, ((len(plain)+chunk-1)/chunk)*kp.Private.Size())
	for off := 0; off < len(plain); off += chunk {
		end := off + chunk
		if end > len(plain) {
			end = len(plain)
		}
		block, err := rsa.EncryptPKCS1v15(rand.Reader, &kp.Private.PublicKey, plain[off:end])
		if err != nil {
			return nil, err
		}
		out = append(out, block...)
	}
	return out, nil
}

// DecryptPKCS1v15Chunked decrypts concatenated PKCS#1 v1.5 ciphertext blocks.
func (kp *KeyPair) DecryptPKCS1v15Chunked(ciphertext []byte) ([]byte, error) {
	blockSize := kp.Private.Size()
	if len(ciphertext) == 0 || len(ciphertext)%blockSize != 0 {
		return nil, fmt.Errorf("RSA ciphertext length %d not aligned to %d", len(ciphertext), blockSize)
	}
	out := make([]byte, 0, len(ciphertext))
	for off := 0; off < len(ciphertext); off += blockSize {
		plain, err := rsa.DecryptPKCS1v15(rand.Reader, kp.Private, ciphertext[off:off+blockSize])
		if err != nil {
			return nil, err
		}
		out = append(out, plain...)
	}
	return out, nil
}

// PublicPEM exports the SubjectPublicKeyInfo PEM matching OpenSSLRSA::loadKey.
func (kp *KeyPair) PublicPEM() ([]byte, error) {
	der, err := x509.MarshalPKIXPublicKey(&kp.Private.PublicKey)
	if err != nil {
		return nil, err
	}
	return pem.EncodeToMemory(&pem.Block{Type: "PUBLIC KEY", Bytes: der}), nil
}
