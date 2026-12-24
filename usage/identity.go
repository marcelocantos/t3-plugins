// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"fmt"
	"net"
	"net/url"
	"strings"
)

// T3 Code verifies a plugin by asking it to prove it wrote its discovery manifest: an HMAC keyed
// by the manifest's secret over the proof prefix, the context, the plugin id, the manifest's
// baseUrl and T3's fresh nonce, one per line. Without the proof T3 refuses the plugin's posts.
const (
	proofPrefix = "t3code-plugin-proof-v2"
	// proofProbe and proofWS name where the proof is given: the HTTP probe or the panel socket.
	proofProbe = "probe"
	proofWS    = "ws"
	// maxNonceLen bounds what is hashed; T3's nonces are 32 hex characters.
	maxNonceLen = 128
	secretBytes = 32
)

// Identity is what this process proves to T3: the secret it wrote into its manifest, bound to
// the exact baseUrl it advertised.
type Identity struct {
	Secret  string
	BaseURL string
}

// NewIdentity makes a fresh secret for an endpoint. T3 refuses a hostname such as localhost, so
// baseURL must carry an IP literal.
func NewIdentity(baseURL string) (*Identity, error) {
	if err := requireIPLiteralURL(baseURL); err != nil {
		return nil, err
	}
	raw := make([]byte, secretBytes)
	if _, err := rand.Read(raw); err != nil {
		return nil, fmt.Errorf("generate plugin secret: %w", err)
	}
	return &Identity{Secret: base64.RawURLEncoding.EncodeToString(raw), BaseURL: baseURL}, nil
}

func requireIPLiteralURL(baseURL string) error {
	u, err := url.Parse(baseURL)
	if err != nil {
		return fmt.Errorf("plugin baseUrl %q: %w", baseURL, err)
	}
	host := strings.Trim(u.Hostname(), "[]")
	if net.ParseIP(host) == nil {
		return fmt.Errorf("plugin baseUrl %q must use an IP address, not a hostname: T3 refuses hostnames", baseURL)
	}
	return nil
}

// Proof is the lowercase hex HMAC-SHA256 T3 expects for this context and nonce.
func (i *Identity) Proof(context, nonce string) string {
	return proofFor(i.Secret, context, pluginID, i.BaseURL, nonce)
}

func proofFor(secret, context, id, baseURL, nonce string) string {
	mac := hmac.New(sha256.New, []byte(secret))
	fmt.Fprintf(mac, "%s\n%s\n%s\n%s\n%s", proofPrefix, context, id, baseURL, nonce)
	return hex.EncodeToString(mac.Sum(nil))
}

// usableNonce reports whether T3's challenge is something worth answering: a non-empty, bounded
// string of lowercase hex, as T3 sends.
func usableNonce(nonce string) bool {
	if nonce == "" || len(nonce) > maxNonceLen {
		return false
	}
	for i := 0; i < len(nonce); i++ {
		if c := nonce[i]; (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
