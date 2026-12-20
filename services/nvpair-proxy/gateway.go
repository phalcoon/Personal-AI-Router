// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"crypto/subtle"
	"crypto/tls"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"time"

	"nvpair-shared/appdir"
)

type gatewayConfig struct {
	Listen  netip.AddrPort
	Network netip.Prefix
	Engines []string
}

// Only the authenticated listener can mark a gateway request. Never accept
// this designation from a forwarding header.
type gatewayRequestKey struct{}

func gatewayRequest(r *http.Request) bool {
	return r.Context().Value(gatewayRequestKey{}) == true
}

// Transport errors can include upstream status lines, URLs or header values.
// Keep the original error for routing decisions, never for gateway history.
func requestDiagnostic(r *http.Request, err error) string {
	if err == nil {
		return ""
	}
	if !gatewayRequest(r) {
		return err.Error()
	}
	switch {
	case errors.Is(err, context.Canceled):
		return "request cancelled"
	case errors.Is(err, context.DeadlineExceeded), errors.Is(err, errFirstBodyTimeout):
		return "request timed out"
	default:
		return "request failed"
	}
}

var gatewayErrorLog = log.New(io.Discard, "", 0)

func (c gatewayConfig) validate() error {
	if (!c.Listen.Addr().IsPrivate() && !c.Listen.Addr().IsLoopback()) || c.Listen.Port() == 0 || !c.Network.Contains(c.Listen.Addr()) || len(c.Engines) == 0 {
		return errors.New("expected private listen IP and port, matching source network and enabled engines")
	}
	for _, name := range c.Engines {
		if _, ok := profileFor(name); !ok {
			return fmt.Errorf("unknown gateway engine %q", name)
		}
	}
	return nil
}

// The gateway has its own TLS identity. It never grants cluster membership.
func (p *Proxy) startGateway(ctx context.Context) error {
	dir, err := appdir.Path("lan-gateway")
	if err != nil {
		return err
	}
	p.managed.init(ctx, p, dir)
	p.managed.scheduler.load(filepath.Join(filepath.Dir(dir), "benchmarks", "qwen4-prose-v1.json"), p.mesh.NodeUUID())
	p.startProfiling(ctx, filepath.Join(filepath.Dir(dir), "benchmarks", "automatic-v1.json"))
	p.managed.scheduler.watchBursts(ctx, filepath.Join(filepath.Dir(dir), "usage.json"), p.mesh.NodeUUID())
	ctx, p.managed.stopLegacy = context.WithCancel(ctx)
	data, err := os.ReadFile(filepath.Join(dir, "config.json"))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var c gatewayConfig
	if err = json.Unmarshal(data, &c); err != nil {
		return err
	}
	if err = c.validate(); err != nil {
		return err
	}
	p.managed.legacy = true
	keys := filepath.Join(dir, "keys")
	if _, err := readGatewayKeys(keys); err != nil {
		return err
	}
	cert, err := tls.LoadX509KeyPair(filepath.Join(dir, "server.crt"), filepath.Join(dir, "server.key"))
	if err != nil {
		return err
	}
	srv := &http.Server{
		Handler:           c.handler(keys, p.gatewayFacade),
		ErrorLog:          gatewayErrorLog,
		TLSConfig:         &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{cert}},
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       2 * time.Minute,
		IdleTimeout:       90 * time.Second,
		MaxHeaderBytes:    32 << 10,
	}
	context.AfterFunc(ctx, func() {
		if err := srv.Close(); err != nil {
			slog.Warn("closing LAN gateway", "err", err)
		}
	})
	go func() {
		// At boot the user service can start before DHCP has assigned the LAN IP.
		var ln net.Listener
		for ctx.Err() == nil {
			ln, err = net.Listen("tcp", c.Listen.String())
			if err == nil {
				break
			}
			slog.Warn("LAN gateway bind failed, retrying", "err", err)
			select {
			case <-ctx.Done():
				return
			case <-time.After(30 * time.Second):
			}
		}
		if ln == nil {
			return
		}
		slog.Info("LAN gateway listening", "address", c.Listen.String())
		if err := srv.ServeTLS(ln, "", ""); err != nil && !errors.Is(err, http.ErrServerClosed) {
			slog.Error("LAN gateway stopped", "err", err)
		}
	}()
	return nil
}

func readGatewayKeys(path string) ([]string, error) {
	b, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	keys := strings.Fields(string(b))
	if len(keys) == 0 {
		return nil, errors.New("empty gateway key list")
	}
	for _, key := range keys {
		if len(key) < 32 {
			return nil, errors.New("gateway key too short")
		}
	}
	return keys, nil
}

func gatewayAuthorized(path string, h http.Header) bool {
	values := h.Values("Authorization")
	if len(values) != 1 {
		return false
	}
	scheme, token, ok := strings.Cut(values[0], " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return false
	}
	keys, err := readGatewayKeys(path)
	if err != nil {
		return false
	}
	valid := 0
	for _, key := range keys {
		valid |= subtle.ConstantTimeCompare([]byte(key), []byte(token))
	}
	return valid == 1
}

func (p *Proxy) gatewayFacade(engine string) http.Handler {
	if f := p.facadeFor(engine); f != nil {
		return http.HandlerFunc(f.handleHTTP)
	}
	return nil
}

func (c gatewayConfig) handler(keys string, lookup func(string) http.Handler) http.Handler {
	return c.authorizedHandler(func(r *http.Request) (*http.Request, bool) {
		return r, gatewayAuthorized(keys, r.Header)
	}, lookup)
}

func (c gatewayConfig) authorizedHandler(auth func(*http.Request) (*http.Request, bool), lookup func(string) http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		peer, err := netip.ParseAddrPort(r.RemoteAddr)
		if err != nil || !(peer.Addr().IsPrivate() || (c.Listen.Addr().IsLoopback() && peer.Addr().IsLoopback())) || !c.Network.Contains(peer.Addr()) {
			writeIngressError(w, http.StatusForbidden, "network", "source outside gateway network")
			return
		}
		r, accepted := auth(r)
		if !accepted {
			w.Header().Set("WWW-Authenticate", "Bearer")
			writeIngressError(w, http.StatusUnauthorized, "auth", "valid bearer key required")
			return
		}
		engine, path := c.Engines[0], r.URL.Path
		for _, name := range c.Engines {
			if rest, ok := strings.CutPrefix(path, "/"+name+"/"); ok {
				if r.Context().Value(applicationKey{}) != nil {
					writeIngressError(w, http.StatusNotFound, "route", "use the unified /v1 endpoint")
					return
				}
				engine, path = name, "/"+rest
				break
			}
		}
		profile, _ := profileFor(engine)
		allowed := r.Method == http.MethodGet && path == "/v1/models"
		if r.Method == http.MethodPost && strings.HasPrefix(path, "/v1/") {
			for _, route := range profile.Routes {
				if route.Role == roleInferencePOST && route.Path == path {
					allowed = true
					break
				}
			}
		}
		if !allowed || r.URL.IsAbs() || r.URL.RawPath != "" || r.URL.RawQuery != "" || r.URL.ForceQuery {
			writeIngressError(w, http.StatusNotFound, "route", "unsupported gateway route")
			return
		}
		next := lookup(engine)
		if next == nil {
			writeIngressError(w, http.StatusServiceUnavailable, "engine", "engine facade unavailable")
			return
		}
		// Rebuild the request boundary before entering the ordinary scheduler.
		// Credentials, cookies, forwarded identity and private PAIR headers stay here.
		req := r.Clone(context.WithValue(r.Context(), gatewayRequestKey{}, true))
		req.Header = make(http.Header)
		for _, name := range []string{"Content-Type", "Accept"} {
			if value := r.Header.Get(name); value != "" {
				req.Header.Set(name, value)
			}
		}
		req.Host = "localhost"
		req.URL.Path = path
		req.RequestURI = path
		req.Trailer = nil
		req.TLS = nil
		next.ServeHTTP(w, req)
	})
}
