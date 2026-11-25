package credential

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/rand"
	"encoding/base64"
	"errors"
	"fmt"
	"os"
	"strings"
)

type Cipher struct {
	aead cipher.AEAD
}

func FromEnvironment() (*Cipher, error) {
	key, path := os.Getenv("BRIGHTFLOW_CREDENTIAL_KEY"), os.Getenv("BRIGHTFLOW_CREDENTIAL_KEY_FILE")
	if key != "" && path != "" {
		return nil, errors.New("configure only one credential key source")
	}
	if path != "" {
		data, err := os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read credential key file: %w", err)
		}
		key = strings.TrimSpace(string(data))
	}
	if key == "" && path == "" {
		return nil, nil
	}
	return New(key)
}

func New(encoded string) (*Cipher, error) {
	key, err := base64.StdEncoding.DecodeString(encoded)
	if err != nil || len(key) != 32 {
		return nil, errors.New("credential key must be a base64-encoded 32-byte key")
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	aead, err := cipher.NewGCMWithRandomNonce(block)
	if err != nil {
		return nil, err
	}
	return &Cipher{aead: aead}, nil
}

const Version = 1

func binding(workspace, id string) []byte {
	return []byte(fmt.Sprintf("brightflow/jira/%d/%s/%s", Version, workspace, id))
}

func (c *Cipher) Seal(workspace, id, token string) []byte {
	return c.aead.Seal(nil, nil, []byte(token), binding(workspace, id))
}

func (c *Cipher) Open(workspace, id string, version int32, ciphertext []byte) (string, error) {
	if version != Version {
		return "", errors.New("unsupported credential key version")
	}
	data, err := c.aead.Open(nil, nil, ciphertext, binding(workspace, id))
	if err != nil {
		return "", errors.New("credential could not be decrypted")
	}
	return string(data), nil
}

func NewID() string {
	id := make([]byte, 16)
	rand.Read(id)
	id[6] = (id[6] & 0x0f) | 0x40
	id[8] = (id[8] & 0x3f) | 0x80
	return fmt.Sprintf("%x-%x-%x-%x-%x", id[:4], id[4:6], id[6:8], id[8:10], id[10:])
}
