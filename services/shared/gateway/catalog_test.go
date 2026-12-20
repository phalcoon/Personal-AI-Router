// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package gateway

import (
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestGatewayCatalog_GrantsFollowIdentityAcrossRenameAndDeletion(t *testing.T) {
	p := New("primary")
	change := func(c Command) {
		t.Helper()
		c.Authority, c.Epoch, c.Revision = p.Authority, p.Epoch, p.Revision
		next, _, err := p.Change(c)
		require.NoError(t, err)
		p = next
	}
	members := []Member{{Engine: "basalt", Model: "native"}, {Engine: "ikllama", Model: "alternate"}}
	change(Command{Action: "alias", Name: "public", Members: members})
	id := p.Aliases[0].ID
	change(Command{Action: "create", Name: "selected", Scope: "selected", Models: []string{id}})
	sources := []Inventory{{Engine: "basalt", Node: "first", Models: []string{"native", "new"}}, {Engine: "ikllama", Node: "second", Models: []string{"alternate", "native"}}}
	list := func() map[string][]Member { return p.Catalog(p.Apps[0], sources) }
	assert.Equal(t, map[string][]Member{"public": members}, list())
	change(Command{Action: "alias", ID: id, Name: "renamed", Members: members})
	assert.Equal(t, map[string][]Member{"renamed": members}, list())
	change(Command{Action: "hide", ID: "native"})
	assert.Equal(t, members[1:], list()["renamed"])
	change(Command{Action: "hide", ID: id})
	assert.Empty(t, list())
	change(Command{Action: "show", ID: id})
	assert.Len(t, list(), 1)
	change(Command{Action: "deleteAlias", ID: id})
	require.Empty(t, p.Apps[0].Models)
	change(Command{Action: "alias", Name: "renamed", Members: members})
	assert.NotEqual(t, id, p.Aliases[0].ID)
	assert.Empty(t, list())
}

func TestGatewayCatalog_RetainingAMemberNameRequiresAnAliasGrant(t *testing.T) {
	p := New("authority")
	members := []Member{{Engine: "basalt", Model: "original"}, {Engine: "ikllama", Model: "alternate"}}
	p, _, err := p.Change(Command{Action: "alias", Name: "original", Members: members, Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision})
	require.NoError(t, err)
	sources := []Inventory{{Engine: "basalt", Models: []string{"original"}}, {Engine: "ikllama", Models: []string{"alternate"}}}
	app := Application{Scope: "selected", State: "enabled", Models: []string{"original"}}
	assert.Empty(t, p.Catalog(app, sources))
	assert.False(t, p.AllowsPublicName(app, "original"))
	app.Models = []string{p.Aliases[0].ID}
	assert.Equal(t, members, p.Catalog(app, sources)["original"])
}

func TestGatewayCatalog_RejectsAmbiguousMembershipAndConflicts(t *testing.T) {
	p := New("primary")
	member := Member{Engine: "basalt", Model: "native"}
	p, _, err := p.Change(Command{Action: "alias", Name: "public", Members: []Member{member}, Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision})
	require.NoError(t, err)
	for _, tc := range []struct{ name, model string }{{"duplicate", "native"}, {"public", "other"}, {"native", "other"}, {"other", "public"}} {
		next, _, err := p.Change(Command{Action: "alias", Name: tc.name, Members: []Member{{Engine: "basalt", Model: tc.model}}, Authority: p.Authority, Epoch: p.Epoch, Revision: p.Revision})
		require.Error(t, err)
		assert.Equal(t, p, next)
	}
}
