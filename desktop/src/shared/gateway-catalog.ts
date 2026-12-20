// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type { GatewayMember, GatewayStatus } from './types/gateway'

export function memberKey(m: GatewayMember) {
    return JSON.stringify([m.engine, m.model])
}

export function gatewayCatalog({ inventory, policy }: GatewayStatus) {
    const members = new Map<string, GatewayMember>()
    const owners = new Map<string, Set<string>>()
    const assigned = new Map<string, string>()
    const names = new Map<string, string>()
    const installed = new Set<string>()
    const visible = new Map<string, string>()
    for (const a of policy.aliases) {
        names.set(a.id, a.name)
        for (const m of a.members) {
            members.set(memberKey(m), m)
            assigned.set(memberKey(m), a.id)
        }
    }
    const reserved = new Set(names.values())
    for (const m of members.values()) reserved.add(m.model)
    const hidden = new Set(policy.hidden)
    for (const s of inventory) {
        for (const model of s.models ?? []) {
            if (model.startsWith('@alias/')) continue
            installed.add(model)
            const m = { engine: s.engine, model }
            const key = memberKey(m)
            members.set(key, m)
            const nodes = owners.get(key) ?? new Set<string>()
            nodes.add(s.node)
            owners.set(key, nodes)
            if (hidden.has(model)) continue
            const id = assigned.get(key) ?? model
            if (!hidden.has(id) && (id !== model || !reserved.has(model)))
                visible.set(id, names.get(id) ?? model)
        }
    }
    const native = [
        ...new Set([
            ...installed,
            ...policy.hidden.filter(id => !names.has(id)),
            ...[...members.values()].map(m => m.model)
        ])
    ].sort()
    return { members, owners, assigned, names, installed, visible, native }
}
