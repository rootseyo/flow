// Package approvaltest signs command approvals the way a passkey does, for tests.
package approvaltest

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"net/url"

	"github.com/BrightNetworks-kr/B-Flow/internal/agent/approval"
)

// Key is a software P-256 passkey.
type Key struct{ private *ecdsa.PrivateKey }

func NewKey() Key {
	private, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		panic(err)
	}
	return Key{private}
}

// Signer returns the public key as base64 SubjectPublicKeyInfo.
func (k Key) Signer() string {
	spki, err := x509.MarshalPKIXPublicKey(&k.private.PublicKey)
	if err != nil {
		panic(err)
	}
	return base64.StdEncoding.EncodeToString(spki)
}

// Sign makes the assertion a browser at origin would return for payload.
func (k Key) Sign(origin string, payload approval.Payload) approval.Approval {
	data, err := json.Marshal(payload)
	if err != nil {
		panic(err)
	}
	return k.SignRaw(origin, string(data), 0x05)
}

// SignRaw signs exact payload text with the given authenticator flags.
func (k Key) SignRaw(origin, payload string, flags byte) approval.Approval {
	master, err := url.Parse(origin)
	if err != nil {
		panic(err)
	}
	challenge := sha256.Sum256([]byte(payload))
	clientData, _ := json.Marshal(map[string]string{
		"type": "webauthn.get", "challenge": base64.RawURLEncoding.EncodeToString(challenge[:]), "origin": origin,
	})
	rpID := sha256.Sum256([]byte(master.Hostname()))
	authData := append(rpID[:], flags, 0, 0, 0, 1)
	clientHash := sha256.Sum256(clientData)
	digest := sha256.Sum256(append(append([]byte{}, authData...), clientHash[:]...))
	signature, err := ecdsa.SignASN1(rand.Reader, k.private, digest[:])
	if err != nil {
		panic(err)
	}
	encode := base64.RawURLEncoding.EncodeToString
	return approval.Approval{
		Payload: payload, CredentialID: encode([]byte("test")), AuthenticatorData: encode(authData),
		ClientDataJSON: encode(clientData), Signature: encode(signature),
	}
}
