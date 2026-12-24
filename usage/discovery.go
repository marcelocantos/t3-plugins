// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net"
	"os"
	"path/filepath"
	"strings"
)

// advertisableAddr reports why a listener cannot be advertised. T3 Code connects only to 127.0.0.1
// and [::1], and the manifest must name the address the listener is bound to; a listener on any
// other address (127.0.0.2, 0.0.0.0, a LAN address) is not reachable that way, and advertising the
// address T3 would use lets another process bind it and relay T3's challenges.
func advertisableAddr(addr net.Addr) error {
	tcp, ok := addr.(*net.TCPAddr)
	if !ok || tcp.Port <= 0 {
		return fmt.Errorf("%v is not a bound TCP address", addr)
	}
	if !tcp.IP.Equal(net.IPv4(127, 0, 0, 1)) && !tcp.IP.Equal(net.IPv6loopback) {
		return fmt.Errorf("T3 Code connects only to 127.0.0.1 and [::1], so a listener on %s is not advertised", tcp.IP)
	}
	return nil
}

// Advertise atomically publishes a T3 Code plugin discovery offer carrying the identity's secret,
// in a file only its owner can read. Cleanup removes only our exact advertisement; another
// instance's replacement is left alone.
func Advertise(ident *Identity) (func() error, error) {
	dataHome := os.Getenv("XDG_DATA_HOME")
	if !filepath.IsAbs(dataHome) {
		home, err := os.UserHomeDir()
		if err != nil {
			return nil, err
		}
		dataHome = filepath.Join(home, ".local", "share")
	}
	dir := filepath.Join(dataHome, "t3code", "plugins")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil, err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return nil, err
	}
	if !info.IsDir() || info.Mode().Perm()&0o022 != 0 {
		return nil, fmt.Errorf("plugin discovery directory must be a private directory: %s", dir)
	}
	data, err := json.Marshal(map[string]any{
		"protocol":   1,
		"id":         pluginID,
		"name":       pluginName,
		"connection": map[string]string{"kind": "server", "baseUrl": ident.BaseURL},
		"secret":     ident.Secret,
	})
	if err != nil {
		return nil, err
	}
	path := filepath.Join(dir, strings.ReplaceAll(pluginID, "/", "+")+".json")
	if existing, err := os.Lstat(path); err == nil && !existing.Mode().IsRegular() {
		return nil, fmt.Errorf("discovery offer is not a regular file: %s", path)
	} else if err != nil && !os.IsNotExist(err) {
		return nil, err
	}
	tmp, err := os.CreateTemp(dir, ".t3-usage-*.json")
	if err != nil {
		return nil, err
	}
	defer os.Remove(tmp.Name())
	if err := tmp.Chmod(0o600); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if _, err := tmp.Write(data); err != nil {
		_ = tmp.Close()
		return nil, err
	}
	if err := tmp.Close(); err != nil {
		return nil, err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return nil, err
	}
	return func() error {
		current, err := os.ReadFile(path)
		if os.IsNotExist(err) {
			return nil
		}
		if err != nil {
			return err
		}
		if !bytes.Equal(current, data) {
			return nil
		}
		return os.Remove(path)
	}, nil
}
