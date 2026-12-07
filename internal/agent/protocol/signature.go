package protocol

import (
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"strconv"
	"strings"
	"time"
)

// SignatureScheme marks requests signed with the agent's Ed25519 key:
//
//	Authorization: BrightFlow-Signature keyId=<hex>,ts=<unix>,nonce=<hex>,sig=<base64url>
//
// The signature covers the method, path, agent name, timestamp, nonce and the
// body's SHA-256, so a captured request cannot be altered, and the master
// accepts each nonce once within the timestamp window.
const SignatureScheme = "BrightFlow-Signature"

// SignatureWindow is how far a request's timestamp may be from the master's clock.
const SignatureWindow = 5 * time.Minute

// KeyID identifies an agent public key: the hex SHA-256 of its 32 bytes.
func KeyID(public ed25519.PublicKey) string {
	sum := sha256.Sum256(public)
	return hex.EncodeToString(sum[:])
}

func signingString(method, path, agent string, timestamp int64, nonce string, body []byte) []byte {
	sum := sha256.Sum256(body)
	return []byte("brightflow-agent-v1\n" + method + "\n" + path + "\n" + agent + "\n" +
		strconv.FormatInt(timestamp, 10) + "\n" + nonce + "\n" + hex.EncodeToString(sum[:]))
}

// Sign returns the Authorization header value for a request.
func Sign(key ed25519.PrivateKey, method, path, agent string, now time.Time, nonce string, body []byte) string {
	timestamp := now.Unix()
	signature := ed25519.Sign(key, signingString(method, path, agent, timestamp, nonce, body))
	return SignatureScheme + " keyId=" + KeyID(key.Public().(ed25519.PublicKey)) + ",ts=" + strconv.FormatInt(timestamp, 10) +
		",nonce=" + nonce + ",sig=" + base64.RawURLEncoding.EncodeToString(signature)
}

// Signature is a parsed signature header.
type Signature struct {
	KeyID     string
	Nonce     []byte
	Timestamp time.Time
	value     []byte
	nonceHex  string
	unix      int64
}

// ParseSignature reads a signature header; ok is false for other schemes or
// malformed values.
func ParseSignature(header string) (Signature, bool) {
	var s Signature
	rest, found := strings.CutPrefix(header, SignatureScheme+" ")
	if !found {
		return s, false
	}
	fields := map[string]string{}
	for _, part := range strings.Split(rest, ",") {
		key, value, ok := strings.Cut(part, "=")
		if !ok || fields[key] != "" {
			return s, false
		}
		fields[key] = value
	}
	var err error
	s.KeyID, s.nonceHex = fields["keyId"], fields["nonce"]
	if raw, e := hex.DecodeString(s.KeyID); e != nil || len(raw) != sha256.Size {
		return s, false
	}
	if s.Nonce, err = hex.DecodeString(s.nonceHex); err != nil || len(s.Nonce) != 16 {
		return s, false
	}
	if s.unix, err = strconv.ParseInt(fields["ts"], 10, 64); err != nil {
		return s, false
	}
	if s.value, err = base64.RawURLEncoding.DecodeString(fields["sig"]); err != nil || len(s.value) != ed25519.SignatureSize {
		return s, false
	}
	s.Timestamp = time.Unix(s.unix, 0)
	return s, true
}

// Verify checks the signature with the agent's public key and the timestamp
// window. The caller must also reject a nonce it has seen.
func (s Signature) Verify(public ed25519.PublicKey, method, path, agent string, body []byte, now time.Time) bool {
	if len(public) != ed25519.PublicKeySize || KeyID(public) != s.KeyID ||
		s.Timestamp.Before(now.Add(-SignatureWindow)) || s.Timestamp.After(now.Add(SignatureWindow)) {
		return false
	}
	return ed25519.Verify(public, signingString(method, path, agent, s.unix, s.nonceHex, body), s.value)
}
