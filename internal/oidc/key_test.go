package oidc_test

import (
	"crypto/rand"
	"crypto/rsa"
)

// rsaKey is a key nobody published.
func rsaKey() (*rsa.PrivateKey, error) { return rsa.GenerateKey(rand.Reader, 2048) }
