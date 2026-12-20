// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

// Package gateway defines the private broker, authority and listener contracts.
package gateway

import (
	"crypto/rand"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/hex"
	"encoding/json"
	"errors"
	"nvpair-shared/usage"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"
	"unicode"
)

const Version = 4

func DefaultOrder() []string {
	return []string{"basalt", "ikllama", "lmstudio", "llamacpp", "vllm", "ollama"}
}

const Grace = 60 * time.Second
const MaxApps = 128

type Application struct {
	ID       string   `json:"id"`
	Name     string   `json:"name"`
	KeyID    string   `json:"keyId"`
	Verifier string   `json:"verifier,omitempty"`
	State    string   `json:"state"`
	Scope    string   `json:"scope"`
	Models   []string `json:"models"`
	LastUsed int64    `json:"lastUsed"`
}

type Policy struct {
	Retention   usage.Retention `json:"retention"`
	EngineOrder []string        `json:"engineOrder"`
	Aliases     []Alias         `json:"aliases,omitempty"`
	Hidden      []string        `json:"hidden,omitempty"`
	Version     int             `json:"version"`
	Authority   string          `json:"authority"`
	Epoch       string          `json:"epoch"`
	Revision    uint64          `json:"revision"`
	Apps        []Application   `json:"apps"`
}

type Listener struct {
	Enabled  bool   `json:"enabled"`
	Listen   string `json:"listen"`
	Network  string `json:"network"`
	Protocol string `json:"protocol"`
	Custom   bool   `json:"custom"`
}

type Command struct {
	Retention   *usage.Days      `json:"retention,omitempty"`
	Confirmed   bool             `json:"confirmed,omitempty"`
	Query       *usage.Query     `json:"query,omitempty"`
	Cursor      *usage.Cursor    `json:"cursor,omitempty"`
	EngineOrder []string         `json:"engineOrder,omitempty"`
	Members     []Member         `json:"members,omitempty"`
	Target      string           `json:"target,omitempty"`
	Action      string           `json:"action"`
	Authority   string           `json:"authority,omitempty"`
	Epoch       string           `json:"epoch,omitempty"`
	Revision    uint64           `json:"revision"`
	ID          string           `json:"id,omitempty"`
	Name        string           `json:"name,omitempty"`
	Scope       string           `json:"scope,omitempty"`
	Models      []string         `json:"models,omitempty"`
	Listener    Listener         `json:"listener"`
	Used        map[string]int64 `json:"used,omitempty"`
}

// Activity is ephemeral and never part of policy, Jobs or usage snapshots.
type Activity struct {
	Model   string    `json:"model"`
	State   string    `json:"state"`
	Decode  *float64  `json:"decode,omitempty"`
	Prefill *float64  `json:"prefill,omitempty"`
	Slots   *int      `json:"slots,omitempty"`
	Busy    *int      `json:"busy,omitempty"`
	Queued  *int      `json:"queued,omitempty"`
	Kind    string    `json:"kind"`
	Rates   []float64 `json:"rates,omitempty"`
	Tiers   []int     `json:"tiers,omitempty"`
	Sample  int64     `json:"sample"`
}

type Benchmark struct {
	Node      string  `json:"node"`
	Engine    string  `json:"engine"`
	Model     string  `json:"model"`
	At        int64   `json:"at"`
	Context   int     `json:"context"`
	Cold      float64 `json:"cold"`
	Estimated bool    `json:"estimated"`
	Warm      float64 `json:"warm"`
	Prompt    float64 `json:"prompt"`
	Decode    float64 `json:"decode"`
	FullSlots int     `json:"fullSlots"`
	FullRate  float64 `json:"fullRate"`
	RAM       uint64  `json:"ram"`
	VRAM      uint64  `json:"vram"`
}

type BenchmarkReport struct {
	Sources []string    `json:"sources"`
	Rows    []Benchmark `json:"rows"`
}

type Status struct {
	Benchmarks    *BenchmarkReport `json:"benchmarks,omitempty"`
	Activity      *Activity        `json:"activity,omitempty"`
	Preview       *usage.Preview   `json:"preview,omitempty"`
	Report        *usage.Report    `json:"report,omitempty"`
	Page          *usage.Page      `json:"page,omitempty"`
	Inventory     []Inventory      `json:"inventory,omitempty"`
	Policy        Policy           `json:"policy"`
	Listener      Listener         `json:"listener"`
	LocalRevision uint64           `json:"localRevision"`
	Online        bool             `json:"online"`
	Fresh         bool             `json:"fresh"`
	Legacy        bool             `json:"legacy"`
	Expires       int64            `json:"expires"`
	Certificate   string           `json:"certificate,omitempty"`
	Secret        string           `json:"secret,omitempty"`
	Problem       string           `json:"problem,omitempty"`
}

type Update struct {
	Listener    Listener `json:"listener"`
	Revision    uint64   `json:"revision"`
	Policy      Policy   `json:"policy"`
	Pin         string   `json:"pin,omitempty"`
	Principal   string   `json:"principal,omitempty"`
	RemainingMS int64    `json:"remainingMs"`
	Retire      bool     `json:"retire"`
}

type Report struct {
	Inventory   []Inventory      `json:"inventory,omitempty"`
	Online      bool             `json:"online"`
	Legacy      bool             `json:"legacy"`
	Expires     int64            `json:"expires"`
	Certificate string           `json:"certificate,omitempty"`
	Used        map[string]int64 `json:"used,omitempty"`
}

func random(n int) string {
	b := make([]byte, n)
	rand.Read(b)
	return hex.EncodeToString(b)
}

func New(authority string) Policy {
	return Policy{Version: Version, Retention: usage.Retention{Days: usage.Default()}, EngineOrder: DefaultOrder(), Authority: authority, Epoch: random(16), Revision: 1, Apps: []Application{}}
}

func (p Policy) Public() Policy {
	p.Apps = slices.Clone(p.Apps)
	for i := range p.Apps {
		p.Apps[i].Verifier = ""
	}
	return p
}

func digest(key string) string {
	h := sha256.Sum256([]byte(key))
	return hex.EncodeToString(h[:])
}

func (p Policy) Authenticate(token string) (Application, bool) {
	if p.Version != Version || !strings.HasPrefix(token, "pair_") || len(token) != 69 {
		return Application{}, false
	}
	hash := digest(token)
	for _, a := range p.Apps {
		if a.State == "enabled" && subtle.ConstantTimeCompare([]byte(a.Verifier), []byte(hash)) == 1 {
			a.Verifier = ""
			return a, true
		}
	}
	return Application{}, false
}

func (a Application) Allows(model string) bool {
	return model != "" && a.State == "enabled" && (a.Scope == "all" || (a.Scope == "selected" && slices.Contains(a.Models, model)))
}

func (p Policy) Validate() error {
	if !p.Retention.Days.Valid() {
		return errors.New("invalid usage retention")
	}
	expected := DefaultOrder()
	if len(p.EngineOrder) != len(expected) {
		return errors.New("invalid engine order")
	}
	for _, engine := range expected {
		if !slices.Contains(p.EngineOrder, engine) {
			return errors.New("engine order must include each supported engine once")
		}
	}
	invalid := errors.New("incompatible or invalid gateway policy")
	if p.Version != Version || p.Epoch == "" || p.Authority == "" || p.Revision == 0 || len(p.Apps) > MaxApps {
		return invalid
	}
	seen := map[string]bool{}
	for _, a := range p.Apps {
		if a.ID == "" || a.KeyID == "" || seen[a.ID] || seen[a.KeyID] || a.ID == a.KeyID || !validAccess(a) {
			return invalid
		}
		seen[a.ID], seen[a.KeyID] = true, true
		switch a.State {
		case "enabled", "disabled":
			if b, err := hex.DecodeString(a.Verifier); err != nil || len(b) != 32 {
				return invalid
			}
		case "revoked":
			if a.Verifier != "" {
				return invalid
			}
		default:
			return invalid
		}
	}
	return p.validateCatalog()
}

func validAccess(a Application) bool {
	if strings.TrimSpace(a.Name) == "" || len(a.Name) > 100 || strings.IndexFunc(a.Name, unicode.IsControl) >= 0 {
		return false
	}
	if a.Scope == "all" {
		return len(a.Models) == 0
	}
	if a.Scope != "selected" || len(a.Models) > 256 {
		return false
	}
	for _, m := range a.Models {
		if strings.TrimSpace(m) == "" || len(m) > 256 || strings.IndexFunc(m, unicode.IsControl) >= 0 {
			return false
		}
	}
	return true
}

// Change returns a detached candidate. The caller must commit before releasing
// the one-time secret. Retrying an old revision never issues another key.
func (p Policy) Change(c Command) (Policy, string, error) {
	fail := func(s string) (Policy, string, error) { return p, "", errors.New(s) }
	if c.Revision != p.Revision || c.Epoch != p.Epoch || c.Authority != p.Authority {
		return fail("policy changed, refresh and retry")
	}
	next := p
	switch c.Action {
	case "retention":
		if !c.Confirmed || c.Retention == nil || !c.Retention.Valid() {
			return fail("preview and confirm valid retention settings")
		}
		next.Retention = p.Retention.Change(*c.Retention, time.Now().UnixMilli())
		next.Revision++
		return next, "", nil
	case "priority":
		next.EngineOrder = slices.Clone(c.EngineOrder)
		next.Revision++
		if err := next.Validate(); err != nil {
			return p, "", err
		}
		return next, "", nil
	case "alias", "deleteAlias", "hide", "show":
		return p.changeCatalog(c)
	}
	next.Apps = slices.Clone(p.Apps)
	i := slices.IndexFunc(next.Apps, func(a Application) bool { return a.ID == c.ID })
	if c.Action == "create" {
		if len(next.Apps) >= MaxApps {
			return fail("application limit reached")
		}
		i = len(next.Apps)
		next.Apps = append(next.Apps, Application{ID: random(16), State: "enabled"})
	} else if i < 0 || next.Apps[i].State == "revoked" {
		return fail("application unavailable")
	}
	a := &next.Apps[i]
	if c.Action == "create" || c.Action == "edit" {
		a.Name = strings.TrimSpace(c.Name)
		a.Scope = c.Scope
		a.Models = append([]string{}, c.Models...)
		if !validAccess(*a) {
			return fail("invalid application name or model scope")
		}
		for j, other := range next.Apps {
			if i != j && other.State != "revoked" && strings.EqualFold(other.Name, a.Name) {
				return fail("application name already exists")
			}
		}
	}
	secret := ""
	switch c.Action {
	case "create", "rotate":
		secret = "pair_" + random(32)
		a.KeyID = random(16)
		a.Verifier = digest(secret)
		a.LastUsed = 0
	case "edit":
	case "enable":
		a.State = "enabled"
	case "disable":
		a.State = "disabled"
	case "revoke":
		a.State = "revoked"
		a.Verifier = ""
	default:
		return fail("unknown gateway operation")
	}
	next.Revision++
	if err := next.Validate(); err != nil {
		return p, "", err
	}
	return next, secret, nil
}

func (p *Policy) MergeUsage(used map[string]int64, now time.Time) bool {
	changed := false
	for i, a := range p.Apps {
		if v := min(used[a.KeyID], now.UnixMilli()); v > a.LastUsed {
			p.Apps[i].LastUsed = v
			changed = true
		}
	}
	return changed
}

func Save(path string, value any) error {
	b, err := json.Marshal(value)
	if err != nil {
		return err
	}
	if err = os.MkdirAll(filepath.Dir(path), 0700); err != nil {
		return err
	}
	f, err := os.CreateTemp(filepath.Dir(path), ".gateway-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err = f.Write(b); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	if err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}
