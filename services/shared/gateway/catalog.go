// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"errors"
	"slices"
	"strings"
	"unicode"

	"nvpair-shared/engines"
)

// A member follows a model across nodes running the same engine. Availability
// is separate so a missing node never changes a grant or deletes a member.
type Member struct {
	Engine string `json:"engine"`
	Model  string `json:"model"`
}
type Inventory struct {
	Engine string   `json:"engine"`
	Node   string   `json:"node"`
	Models []string `json:"models"` // null = unknown, [] = confirmed empty
}
type Alias struct {
	ID      string   `json:"id"`
	Name    string   `json:"name"`
	Members []Member `json:"members"`
}

const aliasPrefix = "@alias/"

func native(s string) bool {
	return s != "" && len(s) <= 256 && strings.TrimSpace(s) == s && strings.IndexFunc(s, unicode.IsControl) < 0 && !strings.HasPrefix(s, aliasPrefix)
}

func (p Policy) validateCatalog() error {
	ids, names, members := map[string]bool{}, map[string]bool{}, map[Member]bool{}
	if len(p.Aliases) > 256 || len(p.Hidden) > 4096 {
		return errors.New("gateway catalog limit reached")
	}
	for _, a := range p.Aliases {
		if !strings.HasPrefix(a.ID, aliasPrefix) || len(a.ID) != len(aliasPrefix)+32 || ids[a.ID] || !native(a.Name) || names[a.Name] || len(a.Members) == 0 || len(a.Members) > 256 {
			return errors.New("alias needs a unique name and at least one model")
		}
		ids[a.ID], names[a.Name] = true, true
		for _, m := range a.Members {
			if _, ok := engines.ByName(m.Engine); !ok || !native(m.Model) || members[m] {
				return errors.New("invalid model or member already assigned to an alias")
			}
			members[m] = true
		}
	}
	// An alias may retain its own native name. Its grants still use the
	// alias ID, so grouping does not widen an existing native grant.
	for _, a := range p.Aliases {
		for _, m := range a.Members {
			if names[m.Model] && a.Name != m.Model {
				return errors.New("alias conflicts with a native model")
			}
		}
	}
	for _, id := range p.Hidden {
		if !native(id) && !ids[id] {
			return errors.New("unknown hidden model")
		}
	}
	for _, a := range p.Apps {
		for _, id := range a.Models {
			if !native(id) && !ids[id] {
				return errors.New("unknown model grant")
			}
		}
	}
	return nil
}

func (p Policy) changeCatalog(c Command) (Policy, string, error) {
	next := p
	next.Aliases = slices.Clone(p.Aliases)
	next.Hidden = slices.Clone(p.Hidden)
	index := slices.IndexFunc(p.Aliases, func(a Alias) bool { return a.ID == c.ID })
	switch c.Action {
	case "show", "hide":
		if c.Action == "hide" && !slices.Contains(next.Hidden, c.ID) {
			next.Hidden = append(next.Hidden, c.ID)
		}
		if c.Action == "show" {
			next.Hidden = slices.DeleteFunc(next.Hidden, func(id string) bool { return id == c.ID })
		}
	case "alias":
		a := Alias{ID: c.ID, Name: c.Name, Members: slices.Clone(c.Members)}
		if c.ID == "" {
			a.ID = aliasPrefix + random(16)
			next.Aliases = append(next.Aliases, a)
		} else if index >= 0 {
			next.Aliases[index] = a
		} else {
			return p, "", errors.New("alias no longer exists")
		}
	case "deleteAlias":
		if index < 0 {
			return p, "", errors.New("alias no longer exists")
		}
		next.Aliases = slices.Delete(next.Aliases, index, index+1)
		removed := func(id string) bool { return id == c.ID }
		next.Hidden = slices.DeleteFunc(next.Hidden, removed)
		next.Apps = slices.Clone(p.Apps)
		for i, a := range next.Apps {
			next.Apps[i].Models = slices.DeleteFunc(slices.Clone(a.Models), removed)
		}
	}
	next.Revision++
	if err := next.Validate(); err != nil {
		return p, "", err
	}
	return next, "", nil
}

// AllowsPublicName classifies an absent route only. It cannot authorize a
// dispatch. An all-model key may request any valid, unreserved native name.
func (p Policy) AllowsPublicName(app Application, name string) bool {
	if !native(name) || slices.Contains(p.Hidden, name) {
		return false
	}
	for _, alias := range p.Aliases {
		if alias.Name == name {
			return app.Allows(alias.ID) && !slices.Contains(p.Hidden, alias.ID) &&
				slices.ContainsFunc(alias.Members, func(m Member) bool {
					return !slices.Contains(p.Hidden, m.Model)
				})
		}
		for _, member := range alias.Members {
			if member.Model == name {
				return false
			}
		}
	}
	return app.Allows(name)
}

// Catalog is the sole public-name lookup for listing and inference. A saved
// alias reserves its display name even if a conflicting install appears later.
func (p Policy) Catalog(app Application, sources []Inventory) map[string][]Member {
	groups := map[Member]Alias{}
	reserved := map[string]bool{}
	for _, a := range p.Aliases {
		reserved[a.Name] = true
		for _, m := range a.Members {
			groups[m] = a
			reserved[m.Model] = true
		}
	}
	hidden := map[string]bool{}
	for _, id := range p.Hidden {
		hidden[id] = true
	}
	result := map[string][]Member{}
	seen := map[Member]bool{}
	for _, s := range sources {
		for _, model := range s.Models {
			m := Member{Engine: s.Engine, Model: model}
			if !native(model) || hidden[model] || seen[m] {
				continue
			}
			seen[m] = true
			id, name := model, model
			if a, ok := groups[m]; ok {
				id, name = a.ID, a.Name
			} else if reserved[model] {
				continue
			}
			if !hidden[id] && app.Allows(id) {
				result[name] = append(result[name], m)
			}
		}
	}
	return result
}
