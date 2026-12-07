// Package approval verifies commands that a workspace administrator signed
// with a passkey (WebAuthn). Agents run shell commands only with an approval
// from a signer pinned in their local configuration, so a compromised master
// cannot run commands of its own.
package approval

import (
	"bytes"
	"crypto"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"net/url"
	"slices"
	"time"
)

const (
	// Console approvals are for one run and expire quickly.
	TypeRun = "run"
	// Workflow approvals cover the fixed commands of a published workflow.
	TypeWorkflow = "workflow"
	// MaxPayload bounds the signed payload.
	MaxPayload = 64 << 10
	// MaxLifetime bounds how long a console approval may stay valid.
	MaxLifetime = 15 * time.Minute
)

// Approval is a WebAuthn assertion over the SHA-256 of Payload.
type Approval struct {
	Payload           string `json:"payload"`
	CredentialID      string `json:"credentialId"`
	AuthenticatorData string `json:"authenticatorData"`
	ClientDataJSON    string `json:"clientDataJSON"`
	Signature         string `json:"signature"`
}

// Step is one command a payload approves, on a named agent or any agent with
// a label.
type Step struct {
	Agent   string `json:"agent,omitempty"`
	Label   string `json:"label,omitempty"`
	Command string `json:"command"`
}

// Payload is what the administrator signed.
type Payload struct {
	Version int    `json:"v"`
	Type    string `json:"type"`
	// ID and Expires apply to console runs: the run's ID, which agents
	// accept only once, and the end of the approval's validity.
	ID      string    `json:"id,omitempty"`
	Expires time.Time `json:"expires,omitzero"`
	Steps   []Step    `json:"steps"`
}

// Signer is a pinned passkey public key in X.509 SubjectPublicKeyInfo form.
type Signer []byte

var (
	ErrInvalid   = errors.New("invalid command approval")
	ErrSignature = errors.New("command approval signature not valid for any trusted signer")
)

func decode(value string) ([]byte, error) {
	if data, err := base64.RawURLEncoding.DecodeString(value); err == nil {
		return data, nil
	}
	return base64.StdEncoding.DecodeString(value)
}

// ParseSigner checks that a base64 SubjectPublicKeyInfo is a P-256, Ed25519
// or RSA (at least 2048 bits) key.
func ParseSigner(value string) (Signer, error) {
	data, err := decode(value)
	if err != nil {
		return nil, ErrInvalid
	}
	if _, err := publicKey(data); err != nil {
		return nil, err
	}
	return data, nil
}

func publicKey(spki []byte) (crypto.PublicKey, error) {
	key, err := x509.ParsePKIXPublicKey(spki)
	if err != nil {
		return nil, ErrInvalid
	}
	switch k := key.(type) {
	case *ecdsa.PublicKey:
		if k.Curve.Params().Name != "P-256" {
			return nil, ErrInvalid
		}
	case ed25519.PublicKey:
	case *rsa.PublicKey:
		if k.N.BitLen() < 2048 {
			return nil, ErrInvalid
		}
	default:
		return nil, ErrInvalid
	}
	return key, nil
}

// Verify checks the assertion against the signers for a master origin such as
// https://app.example.com and returns the signed payload and the index of the
// signer that made it.
func Verify(a Approval, origin string, signers []Signer) (Payload, int, error) {
	var payload Payload
	master, err := url.Parse(origin)
	if err != nil || master.Scheme != "https" || master.Hostname() == "" || len(a.Payload) > MaxPayload {
		return payload, -1, ErrInvalid
	}
	authData, err1 := decode(a.AuthenticatorData)
	clientData, err2 := decode(a.ClientDataJSON)
	signature, err3 := decode(a.Signature)
	if err1 != nil || err2 != nil || err3 != nil || len(authData) < 37 {
		return payload, -1, ErrInvalid
	}
	var client struct {
		Type      string `json:"type"`
		Challenge string `json:"challenge"`
		Origin    string `json:"origin"`
	}
	challenge := sha256.Sum256([]byte(a.Payload))
	if json.Unmarshal(clientData, &client) != nil || client.Type != "webauthn.get" ||
		client.Challenge != base64.RawURLEncoding.EncodeToString(challenge[:]) ||
		client.Origin != master.Scheme+"://"+master.Host {
		return payload, -1, ErrInvalid
	}
	rpID := sha256.Sum256([]byte(master.Hostname()))
	// The user must have been present and verified (Touch ID, PIN, ...).
	if !bytes.Equal(authData[:32], rpID[:]) || authData[32]&0x01 == 0 || authData[32]&0x04 == 0 {
		return payload, -1, ErrInvalid
	}
	clientHash := sha256.Sum256(clientData)
	signed := append(slices.Clone(authData), clientHash[:]...)
	digest := sha256.Sum256(signed)
	signer := -1
	for i, spki := range signers {
		key, err := publicKey(spki)
		if err != nil {
			continue
		}
		var ok bool
		switch k := key.(type) {
		case *ecdsa.PublicKey:
			ok = ecdsa.VerifyASN1(k, digest[:], signature)
		case ed25519.PublicKey:
			ok = ed25519.Verify(k, signed, signature)
		case *rsa.PublicKey:
			ok = rsa.VerifyPKCS1v15(k, crypto.SHA256, digest[:], signature) == nil
		}
		if ok {
			signer = i
			break
		}
	}
	if signer < 0 {
		return payload, -1, ErrSignature
	}
	decoder := json.NewDecoder(bytes.NewReader([]byte(a.Payload)))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&payload) != nil || payload.Version != 1 || len(payload.Steps) == 0 || len(payload.Steps) > 64 ||
		(payload.Type != TypeRun && payload.Type != TypeWorkflow) ||
		(payload.Type == TypeRun && (payload.ID == "" || payload.Expires.IsZero() || len(payload.Steps) != 1)) {
		return payload, -1, ErrInvalid
	}
	return payload, signer, nil
}

// Covers reports whether the payload approves the command for an agent with
// the given name and labels. A console approval must also be for the run and
// not expired.
func (p Payload) Covers(runID, agent string, labels []string, command string, now time.Time) bool {
	if p.Type == TypeRun && (p.ID != runID || !now.Before(p.Expires) || p.Expires.Sub(now) > MaxLifetime) {
		return false
	}
	for _, step := range p.Steps {
		if step.Command == command && ((step.Agent != "" && step.Agent == agent) || (step.Label != "" && slices.Contains(labels, step.Label))) {
			return true
		}
	}
	return false
}
