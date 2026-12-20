// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net"
	"net/http"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"

	"nvpair-shared/gateway"
)

type applicationKey struct{}

func gatewayAllows(r *http.Request, model string) bool {
	a, ok := r.Context().Value(applicationKey{}).(gateway.Application)
	return !ok || a.Allows(model)
}

// Reject ambiguous duplicate or case-variant model fields so two JSON
// implementations cannot disagree about which model was authorized.
func gatewayBodyAllowed(r *http.Request, body []byte, model string) bool {
	if _, ok := r.Context().Value(applicationKey{}).(gateway.Application); !ok {
		return true
	}
	return gatewayAllows(r, model) && validGatewayModel(body, model)
}

func validGatewayModel(body []byte, model string) bool {
	if !json.Valid(body) {
		return false
	}
	d := json.NewDecoder(bytes.NewReader(body))
	if tok, err := d.Token(); err != nil || tok != json.Delim('{') {
		return false
	}
	found := false
	for d.More() {
		k, err := d.Token()
		if err != nil {
			return false
		}
		name, ok := k.(string)
		if !ok {
			return false
		}
		if strings.EqualFold(name, "model") {
			var value string
			if found || name != "model" || d.Decode(&value) != nil || value != model {
				return false
			}
			found = true
		} else {
			var skip json.RawMessage
			if d.Decode(&skip) != nil {
				return false
			}
		}
	}
	return found
}

type managedGateway struct {
	scheduler   finishScheduler
	probes      gatewayProbes
	mu          sync.Mutex
	owner       *Proxy
	dir         string
	legacy      bool
	stopLegacy  context.CancelFunc
	socket      net.Listener
	server      *http.Server
	current     gateway.Update
	deadline    time.Time
	report      gateway.Report
	verifiedKey string
}

func (g *managedGateway) init(ctx context.Context, p *Proxy, dir string) {
	g.owner = p
	g.dir = dir
	g.report.Used = map[string]int64{}
	context.AfterFunc(ctx, func() {
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.server != nil {
			_ = g.server.Close()
		}
	})
}

func (g *managedGateway) authenticate(r *http.Request) (*http.Request, bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	u := g.current
	if !u.Listener.Enabled || !time.Now().Before(g.deadline) || len(r.Header.Values("Authorization")) != 1 {
		return r, false
	}
	if u.Principal != "" {
		g.owner.mesh.Refresh()
		if u.Pin == "" || g.owner.mesh.PeerRecordID(u.Principal) != u.Pin {
			return r, false
		}
	}
	scheme, key, ok := strings.Cut(r.Header.Get("Authorization"), " ")
	if !ok || !strings.EqualFold(scheme, "Bearer") {
		return r, false
	}
	a, ok := u.Policy.Authenticate(key)
	if !ok {
		return r, false
	}
	ctx := context.WithValue(r.Context(), catalogPolicyKey{}, u.Policy)
	return r.WithContext(context.WithValue(ctx, applicationKey{}, a)), true
}

func (g *managedGateway) dispatch(_ string) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		app, ok := r.Context().Value(applicationKey{}).(gateway.Application)
		if !ok {
			writeIngressError(w, http.StatusUnauthorized, "auth", "missing application")
			return
		}
		g.mu.Lock()
		revision := g.current.Revision
		g.report.Used[app.KeyID] = time.Now().UnixMilli()
		g.mu.Unlock()
		sc := &statusCapture{ResponseWriter: w, status: http.StatusOK}
		g.serveCatalog(sc, r, app)
		if sc.status >= 200 && sc.status < 300 && sc.wroteErr == nil && r.Context().Err() == nil {
			g.mu.Lock()
			if g.current.Revision == revision {
				g.verifiedKey = app.KeyID
			}
			g.mu.Unlock()
		}
	})
}

func (g *managedGateway) applyMessage(msg *Message) {
	var u gateway.Update
	if msg.Method != "gateway/update" || json.Unmarshal(msg.Params, &u) != nil {
		g.owner.codec.RespondError(msg.ID, -32602, "invalid gateway update")
		return
	}
	report, err := g.apply(u)
	if err != nil {
		g.owner.codec.RespondError(msg.ID, -32000, err.Error())
		return
	}
	g.owner.codec.Respond(msg.ID, report)
}

func (g *managedGateway) apply(u gateway.Update) (gateway.Report, error) {
	report, err := g.applyPolicy(u)
	// Install revocations and lease changes before any network probes.
	if err == nil && u.Policy.Authority != "" && g.owner != nil {
		report.Inventory = g.inventory(context.Background())
	}
	return report, err
}

func (g *managedGateway) applyPolicy(u gateway.Update) (gateway.Report, error) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if u.Revision < g.current.Revision {
		return gateway.Report{}, errors.New("stale listener settings")
	}
	if u.Listener.Enabled {
		if err := u.Policy.Validate(); err != nil {
			return gateway.Report{}, err
		}
		if u.Policy.Epoch == g.current.Policy.Epoch && u.Policy.Revision < g.current.Policy.Revision {
			return gateway.Report{}, errors.New("stale policy")
		}
	}
	if u.Listener != g.current.Listener || u.Revision != g.current.Revision || u.Listener.Enabled && g.server == nil {
		if err := g.rebind(u.Listener); err != nil {
			return gateway.Report{}, err
		}
		g.verifiedKey = ""
	}
	g.current = u
	g.deadline = time.Now().Add(time.Duration(min(max(u.RemainingMS, 0), gateway.Grace.Milliseconds())) * time.Millisecond)
	if u.Retire && g.legacy {
		verified := false
		for _, a := range u.Policy.Apps {
			if a.State == "enabled" && a.KeyID == g.verifiedKey {
				verified = true
				break
			}
		}
		if !verified {
			return gateway.Report{}, errors.New("complete a successful request on this listener with an active named key first")
		}
		if !u.Listener.Enabled || !g.report.Online || !g.deadline.After(time.Now()) {
			return gateway.Report{}, errors.New("verify an active managed listener first")
		}
		if err := os.Rename(filepath.Join(g.dir, "config.json"), filepath.Join(g.dir, "retired-config.json")); err != nil {
			return gateway.Report{}, errors.New("cannot retire prototype settings")
		}
		g.stopLegacy()
		g.legacy = false
		if err := os.Remove(filepath.Join(g.dir, "keys")); err != nil && !errors.Is(err, os.ErrNotExist) {
			return gateway.Report{}, errors.New("prototype stopped, remove the legacy keys file manually")
		}
	}
	g.report.Legacy = g.legacy
	report := g.report
	report.Used = make(map[string]int64)
	for _, a := range u.Policy.Apps {
		if v := g.report.Used[a.KeyID]; v > 0 {
			report.Used[a.KeyID] = v
		}
	}
	g.report.Used = make(map[string]int64, len(report.Used))
	for id, at := range report.Used {
		g.report.Used[id] = at
	}
	return report, nil
}

func (g *managedGateway) rebind(l gateway.Listener) error {
	if !l.Enabled {
		if g.server != nil {
			_ = g.server.Close()
			g.server = nil
		}
		g.report.Online = false
		g.report.Expires = 0
		g.report.Certificate = ""
		return nil
	}
	addr, err := netip.ParseAddrPort(l.Listen)
	if err != nil {
		return errors.New("enter a private IP and port")
	}
	network, err := netip.ParsePrefix(l.Network)
	if err != nil {
		return errors.New("invalid LAN subnet")
	}
	c := gatewayConfig{Listen: addr, Network: network, Engines: catalogOrder}
	if err := c.validate(); err != nil {
		return err
	}
	if l.Protocol != "http" && l.Protocol != "https" {
		return errors.New("choose HTTP or HTTPS")
	}
	srv := &http.Server{ErrorLog: gatewayErrorLog, ReadHeaderTimeout: 5 * time.Second, ReadTimeout: 2 * time.Minute, IdleTimeout: 90 * time.Second, MaxHeaderBytes: 32 << 10}
	handler := c.authorizedHandler(g.authenticate, g.dispatch)
	srv.Handler = http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		g.mu.Lock()
		active := g.server == srv
		g.mu.Unlock()
		if !active {
			writeIngressError(w, 503, "inactive", "gateway inactive")
			return
		}
		handler.ServeHTTP(w, r)
	})
	var expires int64
	var certificate string
	if l.Protocol == "https" {
		pair, public, err := gatewayCertificate(g.dir, addr.Addr(), l.Custom)
		if err != nil {
			return err
		}
		expires = pair.Leaf.NotAfter.UnixMilli()
		certificate = public
		srv.TLSConfig = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{pair}}
	}
	// Duplicate the listening handle when protocol or certificate changes on
	// the same address. No bind gap and no loss of the old server on failure.
	var ln net.Listener
	if g.server != nil && l.Listen == g.current.Listener.Listen {
		ln, err = duplicateGatewayListener(g.socket)
	} else {
		ln, err = net.Listen("tcp", l.Listen)
	}
	if err != nil {
		return fmt.Errorf("gateway cannot bind %s", l.Listen)
	}
	previous := g.server
	g.server = srv
	g.socket = ln
	g.report.Online = true
	g.report.Expires = expires
	g.report.Certificate = certificate
	if previous != nil {
		_ = previous.Close()
	}
	go func() {
		if srv.TLSConfig != nil {
			_ = srv.ServeTLS(ln, "", "")
		} else {
			_ = srv.Serve(ln)
		}
		g.mu.Lock()
		defer g.mu.Unlock()
		if g.server == srv {
			g.server = nil
			g.report.Online = false
		}
	}()
	return nil
}

func duplicateGatewayListener(ln net.Listener) (net.Listener, error) {
	tcp, ok := ln.(*net.TCPListener)
	if !ok {
		return nil, errors.New("invalid gateway listener")
	}
	file, err := tcp.File()
	if err != nil {
		return nil, err
	}
	defer file.Close()
	return net.FileListener(file)
}

func gatewayCertificate(dir string, ip netip.Addr, custom bool) (tls.Certificate, string, error) {
	var empty tls.Certificate
	prefix := "managed-" + strings.ReplaceAll(ip.String(), ":", "-")
	if custom {
		prefix = "custom"
	}
	certPath, keyPath := filepath.Join(dir, prefix+".crt"), filepath.Join(dir, prefix+".key")
	if _, err := os.Stat(certPath); errors.Is(err, os.ErrNotExist) && !custom {
		if err := generateCertificate(certPath, keyPath, ip); err != nil {
			return empty, "", errors.New("could not create gateway certificate")
		}
	}
	public, err := os.ReadFile(certPath)
	if err != nil || len(public) > 64<<10 {
		return empty, "", errors.New("missing or invalid gateway certificate")
	}
	pair, err := tls.LoadX509KeyPair(certPath, keyPath)
	if err != nil {
		return empty, "", errors.New("check certificate and private key files")
	}
	leaf, err := x509.ParseCertificate(pair.Certificate[0])
	now := time.Now()
	if err != nil || now.Before(leaf.NotBefore) || !now.Before(leaf.NotAfter) || leaf.VerifyHostname(ip.String()) != nil {
		return empty, "", errors.New("certificate expired, not yet valid or missing the listening IP")
	}
	pair.Leaf = leaf
	// Never return the contents of a PEM bundle, which may contain a key.
	return pair, string(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leaf.Raw})), nil
}

func generateCertificate(certPath, keyPath string, ip netip.Addr) error {
	if err := os.MkdirAll(filepath.Dir(certPath), 0700); err != nil {
		return err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return err
	}
	serial, err := rand.Int(rand.Reader, new(big.Int).Lsh(big.NewInt(1), 128))
	if err != nil {
		return err
	}
	now := time.Now()
	template := &x509.Certificate{SerialNumber: serial, Subject: pkix.Name{CommonName: "PAIR gateway"}, NotBefore: now.Add(-time.Minute), NotAfter: now.AddDate(1, 0, 0), IPAddresses: []net.IP{ip.AsSlice()}, KeyUsage: x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}}
	cert, err := x509.CreateCertificate(rand.Reader, template, template, &key.PublicKey, key)
	if err != nil {
		return err
	}
	raw, err := x509.MarshalPKCS8PrivateKey(key)
	if err != nil {
		return err
	}
	if err = os.WriteFile(keyPath, pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: raw}), 0600); err != nil {
		return err
	}
	return os.WriteFile(certPath, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert}), 0600)
}
