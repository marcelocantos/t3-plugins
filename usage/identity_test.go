// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

// T3's published test vector (docs/operations/panel-plugins.md, "Proving identity", in the T3
// Code repo). Proof binds this package's own pluginID, so the vector goes through proofFor.
const (
	vectorSecret = "t3code-test-vector-secret-0123456789abcdef"
	vectorID     = "github.com/example/example"
	vectorURL    = "http://127.0.0.1:49152/plugins/t3"
	vectorNonce  = "00112233445566778899aabbccddeeff"
)

func TestProofMatchesT3sPublishedVector(t *testing.T) {
	got := proofFor(vectorSecret, proofProbe, vectorID, vectorURL, vectorNonce)
	if want := "7b0598f367d35fadc25c5981790b2f08e694dd9ead7d96835707448dc574f627"; got != want {
		t.Fatalf("probe proof %s, want %s", got, want)
	}
	got = proofFor(vectorSecret, proofWS, vectorID, vectorURL, vectorNonce)
	if want := "befdf9c1832237598f0e58883c735ac32f3d7a007ce396703dc704fad011c78a"; got != want {
		t.Fatalf("ws proof %s, want %s", got, want)
	}
}

func TestNonceMustBeBoundedLowercaseHex(t *testing.T) {
	for nonce, want := range map[string]bool{
		vectorNonce:                          true,
		strings.Repeat("a", maxNonceLen):     true,
		strings.Repeat("a", maxNonceLen+1):   false,
		"":                                   false,
		"00112233445566778899AABBCCDDEEFF":   false,
		"0011zz":                             false,
		"00112233445566778899aabbccddeeff\n": false,
	} {
		if got := usableNonce(nonce); got != want {
			t.Errorf("usableNonce(%q) = %v, want %v", nonce, got, want)
		}
	}
}

func TestIdentityRefusesHostnames(t *testing.T) {
	for _, bad := range []string{"http://localhost:9/plugins/t3", "http://example.com:9/plugins/t3"} {
		if _, err := NewIdentity(bad); err == nil {
			t.Errorf("%s accepted", bad)
		}
	}
	for _, good := range []string{"http://127.0.0.1:9/plugins/t3", "http://[::1]:9/plugins/t3"} {
		ident, err := NewIdentity(good)
		if err != nil {
			t.Errorf("%s: %v", good, err)
			continue
		}
		if len(ident.Secret) != 43 {
			t.Errorf("secret %q is not 32 bytes of base64url", ident.Secret)
		}
	}
}

func TestAdvertisedManifestIsPrivateAndHoldsTheSecret(t *testing.T) {
	data := t.TempDir()
	t.Setenv("XDG_DATA_HOME", data)
	ident, err := NewIdentity("http://127.0.0.1:49152" + pluginEndpoint)
	if err != nil {
		t.Fatal(err)
	}
	cleanup, err := Advertise(ident)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(data, "t3code", "plugins", strings.ReplaceAll(pluginID, "/", "+")+".json")
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("manifest mode %v, want 0600", info.Mode().Perm())
	}
	raw, _ := os.ReadFile(path)
	var manifest struct {
		Secret     string `json:"secret"`
		Connection struct {
			BaseURL string `json:"baseUrl"`
		} `json:"connection"`
	}
	if err := json.Unmarshal(raw, &manifest); err != nil {
		t.Fatal(err)
	}
	if manifest.Secret != ident.Secret || manifest.Connection.BaseURL != ident.BaseURL {
		t.Fatalf("manifest %s does not match the identity", raw)
	}
	if err := cleanup(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(path); !os.IsNotExist(err) {
		t.Fatal("manifest survived cleanup")
	}
}

func identityServer(t *testing.T) (*httptest.Server, *Identity) {
	t.Helper()
	srv := httptest.NewServer(nil)
	ident, err := NewIdentity(srv.URL + pluginEndpoint)
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	handler, err := NewHandler(ServerOptions{Identity: ident})
	if err != nil {
		srv.Close()
		t.Fatal(err)
	}
	srv.Config.Handler = handler
	t.Cleanup(srv.Close)
	return srv, ident
}

func TestProbeProvesTheSecretOnlyWhenChallenged(t *testing.T) {
	srv, ident := identityServer(t)
	get := func(nonce string) map[string]any {
		req, _ := http.NewRequest(http.MethodGet, srv.URL+pluginEndpoint, nil)
		if nonce != "" {
			req.Header.Set("X-T3-Nonce", nonce)
		}
		resp, err := http.DefaultClient.Do(req)
		if err != nil {
			t.Fatal(err)
		}
		defer resp.Body.Close()
		var body map[string]any
		if err := json.NewDecoder(resp.Body).Decode(&body); err != nil {
			t.Fatal(err)
		}
		return body
	}
	if _, ok := get("")["proof"]; ok {
		t.Fatal("proof without a challenge")
	}
	if got, want := get(vectorNonce)["proof"], ident.Proof(proofProbe, vectorNonce); got != want {
		t.Fatalf("proof %v, want %s", got, want)
	}
}

func TestHelloGetsAHelloAck(t *testing.T) {
	srv, ident := identityServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+pluginEndpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "hello", "protocol": 1, "nonce": vectorNonce}); err != nil {
		t.Fatal(err)
	}
	var ack struct {
		Type  string `json:"type"`
		Proof string `json:"proof"`
	}
	if err := wsjson.Read(ctx, conn, &ack); err != nil {
		t.Fatal(err)
	}
	if ack.Type != "hello-ack" || ack.Proof != ident.Proof(proofWS, vectorNonce) {
		t.Fatalf("ack %+v", ack)
	}
	// The socket then serves as before.
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "subscribe", "protocol": 1, "subscriptionId": "s1"}); err != nil {
		t.Fatal(err)
	}
	var frame struct {
		Type string `json:"type"`
	}
	if err := wsjson.Read(ctx, conn, &frame); err != nil || frame.Type != "panels" {
		t.Fatalf("frame %+v, err %v", frame, err)
	}
}

func TestBadHelloClosesTheSocket(t *testing.T) {
	srv, _ := identityServer(t)
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	conn, _, err := websocket.Dial(ctx, "ws"+strings.TrimPrefix(srv.URL, "http")+pluginEndpoint, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer conn.CloseNow()
	if err := wsjson.Write(ctx, conn, map[string]any{"type": "hello", "protocol": 1}); err != nil {
		t.Fatal(err)
	}
	var v any
	if err := wsjson.Read(ctx, conn, &v); websocket.CloseStatus(err) != websocket.StatusPolicyViolation {
		t.Fatalf("read %v, err %v", v, err)
	}
}

func TestAdvertisableAddr_OnlyWhatT3Connects(t *testing.T) {
	for _, tc := range []struct {
		ip   net.IP
		want bool
	}{
		{net.IPv4(127, 0, 0, 1), true},
		{net.IPv6loopback, true},
		{net.IPv4(127, 0, 0, 2), false},
		{net.IPv4zero, false},
		{net.IPv6unspecified, false},
		{net.IPv4(192, 168, 1, 5), false},
	} {
		err := advertisableAddr(&net.TCPAddr{IP: tc.ip, Port: 49152})
		if (err == nil) != tc.want {
			t.Errorf("advertisableAddr(%v) = %v, want advertised %v", tc.ip, err, tc.want)
		}
	}
}
