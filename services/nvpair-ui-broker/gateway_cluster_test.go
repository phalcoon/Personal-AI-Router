// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"nvpair-shared/clustertrusttest"
	"nvpair-shared/gateway"
	"nvpair-shared/noderec"
	"nvpair-shared/usage"
	"nvpair-ui-broker/relay"
	"nvpair-ui-broker/workloadstore"
)

func pairedGatewayFixture(t *testing.T) (*Broker, *Broker, func() int, gateway.Status) {
	t.Helper()
	dir := os.Getenv("NVPAIR_TEST_ENGINE_BIN_DIR")
	proxy := os.Getenv("NVPAIR_TEST_PROXY_BINARY")
	if dir == "" || proxy == "" {
		t.Skip("requires staged proxy and engine manager")
	}
	const primary = "4140221c-aea8-4e64-85e4-5958b0fc89fe"
	const replica = "27326dc1-39af-4275-8d8b-2bdd80114175"
	makeNode := func(id string) *Broker {
		t.Helper()
		b := &Broker{nodeID: id, clusterDir: t.TempDir(), relayDir: relay.NewDirectory()}
		b.gatewayState.path = filepath.Join(t.TempDir(), "managed.json")
		b.usage = openUsage("", id, usageNow())
		b.workloads = workloadstore.New()
		clustertrusttest.WriteKeypair(t, b.clusterDir, id)
		return b
	}
	a, b := makeNode(primary), makeNode(replica)
	pin := func(owner, peer *Broker) {
		t.Helper()
		cert, err := os.ReadFile(filepath.Join(peer.clusterDir, "node.crt"))
		require.NoError(t, err)
		clustertrusttest.WritePeerPinFromCertificate(t, owner.clusterDir, peer.nodeID, cert)
	}
	pin(a, b)
	pin(b, a)
	port := func() int {
		t.Helper()
		l, err := net.Listen("tcp", "127.0.0.1:0")
		require.NoError(t, err)
		n := l.Addr().(*net.TCPAddr).Port
		require.NoError(t, l.Close())
		return n
	}
	start := func(node *Broker) int {
		t.Helper()
		t.Setenv("XDG_CONFIG_HOME", t.TempDir())
		control := port()
		worker, err := startRPCWorker("engine-manager", filepath.Join(dir, "nvpair-engine-manager"), []string{"--cluster-dir", node.clusterDir, "--control-port", strconv.Itoa(control)}, func(method string, params json.RawMessage) {
			if method == "engine:settings-request" {
				node.handleSettingsRelay(params)
			}
		})
		require.NoError(t, err)
		node.setEngineMgr(worker)
		t.Cleanup(worker.Stop)
		pp, err := startProxy("proxy", proxy, "warn", node.relayDir, func(method string, params json.RawMessage) { node.routeProcessScopedProxyNotification(method, params) }, "--cluster-dir", node.clusterDir)
		require.NoError(t, err)
		node.setProxy(pp)
		t.Cleanup(pp.Stop)
		return control
	}
	pa, pb := start(a), start(b)
	link := func(local, peer *Broker, control int) {
		t.Helper()
		record := noderec.DirectoryNode{HostUUID: peer.nodeID, ClusterUUID: peer.nodeID, DiscoveryRecordID: peer.nodeID, IdentityVerification: noderec.IdentityPinned, Trusted: true, IP: "127.0.0.1", Services: map[noderec.ServiceKey]noderec.ServiceStatus{noderec.ServiceEngineControl: {Port: control}}}
		local.relayDir.Apply("discovery:node-added", record)
		require.NoError(t, local.getEngineMgr().Notify(noderec.NotifyNodes, noderec.GetNodesResult{Nodes: []noderec.DirectoryNode{record}}))
	}
	link(a, b, pb)
	link(b, a, pa)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Second)
	defer cancel()
	var connected gateway.Status
	var err error
	require.EventuallyWithT(t, func(c *assert.CollectT) {
		connected, err = b.manageGateway(ctx, gateway.Command{Action: "connect", Authority: primary}, "")
		assert.NoError(c, err)
	}, 8*time.Second, 150*time.Millisecond)
	require.True(t, connected.Fresh)
	require.Empty(t, connected.Problem)
	return a, b, port, connected
}

func TestGatewayCluster_PropagatesKeysAndRevocationAcrossProcesses(t *testing.T) {
	a, b, port, connected := pairedGatewayFixture(t)
	primary, replica := a.nodeID, b.nodeID
	ctx := t.Context()
	// Exercise the same pinned control connection as a remote Activity panel.
	profile, ok := engineProxyProfileFor("basalt")
	require.True(t, ok)
	a.setServeCtx(ctx)
	a.engineProxy(profile).backendPort.Store(12345)
	a.activity.port = 12345
	a.activity.last = projectBasalt(sampleEvent(t, "experts", 576))
	a.activity.last.Sample = usageNow()
	sample, err := b.activityStatus(ctx, primary)
	require.NoError(t, err)
	require.NotNil(t, sample.Activity)
	require.Len(t, sample.Activity.Rates, 576)
	require.Empty(t, sample.Policy.Apps)
	now := usageNow()
	require.True(t, a.usage.record(usageFixture(t, primary, 1, now), now))
	b.pullUsage(ctx, connected.Policy, primary)
	usageStatus, err := b.manageGateway(ctx, gateway.Command{Action: "usage", Query: &usage.Query{Tier: 2, From: now - usage.Day, Until: now + 1, Group: "gateway"}}, "")
	require.NoError(t, err)
	require.EqualValues(t, 1, usageStatus.Report.Totals.Completed)
	change := gateway.Command{Action: "previewRetention", Authority: primary, Epoch: connected.Policy.Epoch, Revision: connected.Policy.Revision, Retention: &usage.Days{Detail: 30, Hourly: 60}}
	preview, err := b.manageGateway(ctx, change, "")
	require.NoError(t, err)
	require.Equal(t, 2, preview.Preview.Daily)
	change.Action = "retention"
	change.Confirmed = true
	connected, err = b.manageGateway(ctx, change, "")
	require.NoError(t, err)
	require.Equal(t, *change.Retention, connected.Policy.Retention.Days)
	require.Len(t, b.usage.rows, 4)
	require.Len(t, a.usage.rows, 4)
	members := []gateway.Member{{Engine: "basalt", Model: "offline"}}
	connected, err = b.manageGateway(ctx, gateway.Command{Action: "alias", Authority: primary, Name: "public", Members: members, Epoch: connected.Policy.Epoch, Revision: connected.Policy.Revision}, "")
	require.NoError(t, err)
	require.Len(t, connected.Policy.Aliases, 1)
	primaryStatus, err := a.manageGateway(ctx, gateway.Command{Action: "status"}, "")
	require.NoError(t, err)
	require.Equal(t, connected.Policy.Aliases, primaryStatus.Policy.Aliases)
	require.Equal(t, members, primaryStatus.Policy.Aliases[0].Members)
	order := gateway.DefaultOrder()
	order[0], order[1] = order[1], order[0]
	connected, err = b.manageGateway(ctx, gateway.Command{Action: "priority", EngineOrder: order, Authority: primary, Epoch: connected.Policy.Epoch, Revision: connected.Policy.Revision}, "")
	require.NoError(t, err)
	primaryStatus, err = a.manageGateway(ctx, gateway.Command{Action: "status"}, "")
	require.NoError(t, err)
	assert.Equal(t, order, primaryStatus.Policy.EngineOrder)
	assert.Equal(t, order, connected.Policy.EngineOrder)
	created, err := b.manageGateway(ctx, gateway.Command{Action: "create", Authority: primary, Name: "fixture", Scope: "all", Revision: connected.Policy.Revision, Epoch: connected.Policy.Epoch}, "")
	require.NoError(t, err)
	require.NotEmpty(t, created.Secret)
	require.Len(t, created.Policy.Apps, 1)
	assert.Empty(t, created.Policy.Apps[0].Verifier)
	listen := func(n *Broker) string {
		t.Helper()
		addr := "127.0.0.1:" + strconv.Itoa(port())
		out, err := n.manageGateway(ctx, gateway.Command{Action: "listener", Listener: gateway.Listener{Listen: addr, Network: "127.0.0.0/8", Protocol: "http", Enabled: true}}, "")
		require.NoError(t, err)
		require.True(t, out.Online)
		return "http://" + addr + "/v1/models"
	}
	local, remote := listen(a), listen(b)
	// A failed move must leave the previous listener available both in the
	// running process and after restoration from the node's settings file.
	before := b.gatewayState.record
	_, err = b.manageGateway(ctx, gateway.Command{Action: "listener", Revision: before.Revision, Listener: a.gatewayState.record.Listener}, "")
	require.Error(t, err)
	cold := gatewayCoordinator{path: b.gatewayState.path}
	require.NoError(t, cold.load(replica))
	assert.Equal(t, before.Listener, cold.record.Listener)
	assert.Zero(t, cold.remaining(time.Now()))
	status := func(url string) int {
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
		if err != nil {
			return 0
		}
		req.Header.Set("Authorization", "Bearer "+created.Secret)
		res, err := http.DefaultClient.Do(req)
		if err != nil {
			return 0
		}
		defer res.Body.Close()
		return res.StatusCode
	}
	// No facade is enabled. Reaching the unavailable facade proves admission.
	require.Equal(t, http.StatusServiceUnavailable, status(local))
	require.Equal(t, http.StatusServiceUnavailable, status(remote))
	_, err = a.manageGateway(ctx, gateway.Command{Action: "revoke", Authority: primary, Epoch: created.Policy.Epoch, Revision: created.Policy.Revision, ID: created.Policy.Apps[0].ID}, "")
	require.NoError(t, err)
	assert.Equal(t, http.StatusUnauthorized, status(local))
	require.Eventually(t, func() bool { return status(remote) == http.StatusUnauthorized }, 5*time.Second, 50*time.Millisecond)
}
