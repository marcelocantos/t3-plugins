// Copyright 2026 Marcelo Cantos
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"embed"
	"encoding/json"
	"io"
	"io/fs"
	"net"
	"net/http"
	"strings"
	"time"

	"github.com/coder/websocket"
	"github.com/coder/websocket/wsjson"
)

const (
	pluginID       = "github.com/marcelocantos/t3-usage"
	pluginName     = "Usage"
	pluginEndpoint = "/plugins/t3"
	appPath        = pluginEndpoint + "/app/"
	requestTimeout = 5 * time.Second
)

//go:embed all:ui/dist
var uiDist embed.FS

// ServerOptions configures the HTTP + WebSocket handler.
type ServerOptions struct {
	Store       *Store
	PublicHosts []string
}

// snapshotUnavailable is the only error body the snapshot routes write.
// It is pre-encoded so a request never calls encoding/json.
var snapshotUnavailable = []byte("{\"error\":\"could not read usage database\"}\n")

// NewHandler constructs the HTTP handler serving:
//   - GET /plugins/t3 (T3 discovery probe + WebSocket panel protocol)
//   - GET /plugins/t3/app/ (embedded usage SPA)
//   - GET /plugins/t3/app/api/snapshot (read-only snapshot JSON)
//   - GET /api/plan-usage (read-only snapshot JSON for Android widget / tunnel)
//   - GET /health
func NewHandler(opts ServerOptions) (http.Handler, error) {
	assets, err := fs.Sub(uiDist, "ui/dist")
	if err != nil {
		return nil, err
	}
	allowedPublic := map[string]bool{}
	for _, h := range opts.PublicHosts {
		h = strings.ToLower(strings.TrimSpace(h))
		if h != "" {
			allowedPublic[h] = true
		}
	}

	writeSnapshot := func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		w.Header().Set("Content-Type", "application/json")
		body := opts.Store.ServedSnapshot()
		if len(body) == 0 {
			w.WriteHeader(http.StatusInternalServerError)
			_, _ = w.Write(snapshotUnavailable)
			return
		}
		_, _ = w.Write(body)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+pluginEndpoint, handlePanels)
	mux.HandleFunc("GET "+appPath+"api/snapshot", writeSnapshot)
	mux.Handle("GET "+appPath, http.StripPrefix(strings.TrimSuffix(appPath, "/"), http.FileServer(http.FS(assets))))
	mux.HandleFunc("GET /api/plan-usage", writeSnapshot)
	mux.HandleFunc("GET /health", func(w http.ResponseWriter, _ *http.Request) {
		_, _ = io.WriteString(w, "ok\n")
	})

	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		host := hostWithoutPort(r.Host)
		isLoopback := isLoopbackHost(host)

		// T3 plugin endpoints strictly require a loopback Host and forbid foreign browser Origins.
		if strings.HasPrefix(r.URL.Path, pluginEndpoint) {
			if !isLoopback {
				http.Error(w, "loopback host required", http.StatusForbidden)
				return
			}
			origin := r.Header.Get("Origin")
			if origin != "" && (strings.EqualFold(r.Header.Get("Upgrade"), "websocket") || origin != "http://"+r.Host) {
				http.Error(w, "browser origins are not accepted", http.StatusForbidden)
				return
			}
			mux.ServeHTTP(w, r)
			return
		}

		// Public read-only endpoints (/api/plan-usage, /health) accept loopback hosts
		// or explicitly allowlisted tunnel hostnames (e.g. jevons.canticode.com via ngrok).
		if !isLoopback && !allowedPublic[strings.ToLower(host)] {
			http.Error(w, "host not allowed", http.StatusForbidden)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" &&
			origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "cross-origin requests are not accepted", http.StatusForbidden)
			return
		}
		mux.ServeHTTP(w, r)
	}), nil
}

func hostWithoutPort(hostport string) string {
	host, _, err := net.SplitHostPort(hostport)
	if err == nil {
		return host
	}
	return strings.TrimPrefix(strings.TrimSuffix(hostport, "]"), "[")
}

func isLoopbackHost(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}

func handlePanels(w http.ResponseWriter, r *http.Request) {
	if !strings.EqualFold(r.Header.Get("Upgrade"), "websocket") {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"protocol": 1,
			"id":       pluginID,
			"name":     pluginName,
		})
		return
	}
	conn, err := websocket.Accept(w, r, nil)
	if err != nil {
		return
	}
	defer conn.CloseNow()
	conn.SetReadLimit(64 << 10)
	for {
		var msg struct {
			Type           string `json:"type"`
			Protocol       int    `json:"protocol"`
			SubscriptionID string `json:"subscriptionId"`
		}
		if err := wsjson.Read(r.Context(), conn, &msg); err != nil {
			return
		}
		if msg.SubscriptionID == "" || len(msg.SubscriptionID) > 256 ||
			(msg.Type != "subscribe" && msg.Type != "unsubscribe") ||
			(msg.Type == "subscribe" && msg.Protocol != 1) {
			_ = conn.Close(websocket.StatusPolicyViolation, "invalid panel subscription")
			return
		}
		if msg.Type == "unsubscribe" {
			continue
		}
		ctx, cancel := context.WithTimeout(r.Context(), requestTimeout)
		err = wsjson.Write(ctx, conn, map[string]any{
			"type":           "panels",
			"subscriptionId": msg.SubscriptionID,
			"panels": []any{
				map[string]any{
					"kind":       "web",
					"id":         "usage",
					"title":      pluginName,
					"path":       appPath,
					"height":     240,
					"supersedes": []string{"usage"},
				},
			},
		})
		cancel()
		if err != nil {
			return
		}
	}
}
