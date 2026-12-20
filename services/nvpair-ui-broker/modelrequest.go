// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

package main

import (
	"context"
	"encoding/json"
	"net/http"
	settings "nvpair-shared/enginesettings"
	"nvpair-shared/modelrequest"
	"time"
)

// relayModelPreparation carries operational metadata between supervised
// workers. Inference content remains exclusively in the proxy data plane.
func (b *Broker) relayModelPreparation(method string, params json.RawMessage) bool {
	if method != modelrequest.Request && method != modelrequest.Cancel {
		return false
	}
	var request modelrequest.Preparation
	if json.Unmarshal(params, &request) != nil || request.ID == "" || request.Engine == "" {
		return true
	}
	profile, ok := engineProxyProfileFor(request.Engine)
	if !ok || (!profile.LoadOnRequest && !request.IdleUnload) {
		return true
	}
	worker := b.getEngineMgr()
	target := modelrequest.EngineRequest
	if method == modelrequest.Cancel {
		target = modelrequest.EngineCancel
	}
	if worker != nil {
		if err := worker.Notify(target, request); err == nil {
			return true
		}
	}
	if proxy := b.engineProxyHandle(profile); proxy != nil {
		_ = proxy.peer.Notify(modelrequest.ReplyMethod, modelrequest.Reply{ID: request.ID, Engine: request.Engine, Error: "engine manager is unavailable", Status: http.StatusServiceUnavailable})
	}
	return true
}

func (b *Broker) relayModelPrepared(method string, params json.RawMessage) bool {
	if method != modelrequest.EngineReply {
		return false
	}
	var reply modelrequest.Reply
	if json.Unmarshal(params, &reply) != nil {
		return true
	}
	profile, ok := engineProxyProfileFor(reply.Engine)
	if !ok {
		return true
	}
	if proxy := b.engineProxyHandle(profile); proxy != nil {
		_ = proxy.peer.Notify(modelrequest.ReplyMethod, params)
	}
	return true
}

func (b *Broker) resetModelPreparations() {
	for _, profile := range engineProxyProfiles {

		if proxy := b.engineProxyHandle(profile); proxy != nil {
			_ = proxy.peer.Notify(modelrequest.Reset, nil)
		}
	}
}

func (b *Broker) cancelOrphanedModelPreparations() {
	if manager := b.getEngineMgr(); manager != nil {
		_ = manager.Notify(modelrequest.EngineCancelAll, nil)
	}
}

// Share one inventory sweep across the facades. Polling never counts as use.
func (b *Broker) runIdleInventory(ctx context.Context) {
	ticker := time.NewTicker(autoAdvertiseInterval)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
		manager := b.getEngineMgr()
		if manager == nil {
			continue
		}
		poll, cancel := context.WithTimeout(ctx, autoAdvertiseInterval)
		raw, rpcErr, err := manager.Call(poll, "engine:models", nil)
		cancel()
		if err != nil || rpcErr != nil {
			continue
		}
		b.publishLocalModelInventory(raw)
		var inventory struct {
			Loaded map[string][]string `json:"loadedByEngine"`
		}
		if json.Unmarshal(raw, &inventory) != nil {
			continue
		}
		b.engineConfigMu.Lock()
		if b.loadEngineSettingsLocked() == nil {
			for engine, loaded := range inventory.Loaded {
				profile, ok := engineProxyProfileFor(engine)
				if !ok || !b.proxyEnabled(profile) {
					continue
				}
				minutes := settings.DefaultIdleMinutes
				if record := b.engineSettings[engine]; record != nil {
					if record.Snapshot.Phase == "applying" {
						continue
					}
					if n := record.Snapshot.Settings.IdleMinutes; n != 0 {
						minutes = n
					}
				}
				if proxy := b.engineProxyHandle(profile); proxy != nil {
					_ = proxy.peer.Notify(modelrequest.IdleCheck, modelrequest.IdleInventory{Engine: engine, Minutes: minutes, Loaded: loaded})
				}
			}
		}
		b.engineConfigMu.Unlock()
	}
}

// Publish before forwarding the model-list event to clients. The acknowledged
// update prevents a newly downloaded model from briefly disappearing between
// the UI inventory and the scanner's next enrichment sweep.
func (b *Broker) publishLocalModelInventory(raw json.RawMessage) {
	if b.nodeID == "" {
		return
	}
	var inventory struct {
		RequestableByEngine map[string][]string `json:"requestableByEngine"`
	}
	if json.Unmarshal(raw, &inventory) != nil {
		return
	}
	for _, profile := range engineProxyProfiles {
		models, known := inventory.RequestableByEngine[profile.Name]
		if !profile.LoadOnRequest || !known {
			continue
		}
		b.callProxyManual(b.engineProxyHandle(profile), profile.Name, "node/set-local-models", modelrequest.LocalInventory{Engine: profile.Name, ID: b.nodeID, Models: append([]string{}, models...), EnginePort: int(b.engineProxy(profile).backendPort.Load()), Enabled: b.engineProxy(profile).requestEnabled.Load()}, "model-inventory")
	}
}
