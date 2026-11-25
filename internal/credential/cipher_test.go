package credential

import (
	"bytes"
	"crypto/rand"
	"encoding/base64"
	"testing"
)

func TestCredentialCipher(t *testing.T) {
	var key [32]byte
	rand.Read(key[:])
	cipher, err := New(base64.StdEncoding.EncodeToString(key[:]))
	if err != nil {
		t.Fatal(err)
	}
	value := rand.Text()
	one, two := cipher.Seal("workspace", "connection", value), cipher.Seal("workspace", "connection", value)
	if bytes.Equal(one, two) || bytes.Contains(one, []byte(value)) {
		t.Fatal("ciphertext or nonce not random")
	}
	token, err := cipher.Open("workspace", "connection", Version, one)
	if err != nil || token != value {
		t.Fatal("credential round trip failed")
	}
	if _, err = cipher.Open("another", "connection", Version, one); err == nil {
		t.Fatal("credential binding should reject other workspace")
	}
	if _, err = cipher.Open("workspace", "another", Version, one); err == nil {
		t.Fatal("credential binding should reject other connection")
	}
	one[len(one)-1] ^= 1
	if _, err = cipher.Open("workspace", "connection", Version, one); err == nil {
		t.Fatal("accepted tampered ciphertext")
	}
}
