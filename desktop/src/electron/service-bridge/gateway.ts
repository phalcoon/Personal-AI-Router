// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

import type {
    ActivityFrame,
    GatewayApplication,
    GatewayStatus,
    UsageStats,
    RetentionDays
} from '@/shared/types/gateway'
import { EngineManagerNames } from '@/shared/constants/engines'
import type { JsonObject, JsonValue } from './json-rpc-subprocess'

function invalid(): never {
    throw new Error('Incompatible gateway response. Update PAIR on this node.')
}
function object(value: JsonValue | undefined): JsonObject {
    return value && typeof value === 'object' && !Array.isArray(value) ? value : invalid()
}
function text(value: JsonValue | undefined): string {
    return typeof value === 'string' ? value : invalid()
}
function number(value: JsonValue | undefined): number {
    return typeof value === 'number' && Number.isSafeInteger(value) && value >= 0
        ? value
        : invalid()
}
function measurement(value: JsonValue | undefined): number {
    return typeof value === 'number' && Number.isFinite(value) && value >= 0 ? value : invalid()
}

function flag(value: JsonValue | undefined): boolean {
    return typeof value === 'boolean' ? value : invalid()
}

function list(value: JsonValue | undefined): JsonValue[] {
    return value === undefined ? [] : Array.isArray(value) ? value : invalid()
}
function application(value: JsonValue): GatewayApplication {
    const a = object(value)
    const { scope, state, models } = a
    if (
        'verifier' in a ||
        (scope !== 'all' && scope !== 'selected') ||
        (state !== 'enabled' && state !== 'disabled' && state !== 'revoked') ||
        !Array.isArray(models)
    )
        return invalid()
    return {
        id: text(a.id),
        keyId: text(a.keyId),
        name: text(a.name),
        state,
        scope,
        models: models.map(text),
        lastUsed: number(a.lastUsed)
    }
}

function retention(value: JsonValue | undefined, preview = false): RetentionDays {
    const r = object(value)
    function days(v: JsonValue | undefined) {
        if (preview) return number(v)
        if (v === -1) return v
        const n = number(v)
        return n <= 36500 ? n : invalid()
    }
    return { detail: days(r.detail), hourly: days(r.hourly), daily: days(r.daily) }
}
function stats(value: JsonValue | undefined): UsageStats {
    const raw = object(value)
    const rate = raw.rateSum ?? 0
    if (typeof rate !== 'number' || !Number.isFinite(rate) || rate < 0) return invalid()
    return {
        active: number(raw.active ?? 0),
        completed: number(raw.completed ?? 0),
        failed: number(raw.failed ?? 0),
        cancelled: number(raw.cancelled ?? 0),
        attempts: number(raw.attempts ?? 0),
        failedAttempts: number(raw.failedAttempts ?? 0),
        attemptMs: number(raw.attemptMs ?? 0),
        input: number(raw.input ?? 0),
        output: number(raw.output ?? 0),
        reasoning: number(raw.reasoning ?? 0),
        tokens: number(raw.tokens ?? 0),
        reported: number(raw.reported ?? 0),
        inputReported: number(raw.inputReported ?? 0),
        outputReported: number(raw.outputReported ?? 0),
        reasoningReported: number(raw.reasoningReported ?? 0),
        latencyMs: number(raw.latencyMs ?? 0),
        latencySamples: number(raw.latencySamples ?? 0),
        durationMs: number(raw.durationMs ?? 0),
        durationSamples: number(raw.durationSamples ?? 0),
        rateSamples: number(raw.rateSamples ?? 0),
        rateSum: rate
    }
}

function activity(value: JsonValue): ActivityFrame {
    const a = object(value)
    const kind = a.kind
    if (kind !== 'experts' && kind !== 'weights' && kind !== 'inference') return invalid()
    function rate(v: JsonValue | undefined) {
        return typeof v === 'number' && Number.isFinite(v) && v >= 0 && v <= 1e12 ? v : invalid()
    }
    const rates = list(a.rates),
        tiers = list(a.tiers)
    if (
        rates.length !== (kind === 'experts' ? 576 : 0) ||
        tiers.length !== (kind === 'inference' ? 0 : 576)
    )
        return invalid()
    const state = text(a.state),
        model = text(a.model)
    if (
        ![
            'unloaded',
            'asleep',
            'loading',
            'idle',
            'ready',
            'generating',
            'reading',
            'busy',
            'processing'
        ].includes(state) ||
        model.length > 256
    )
        return invalid()
    return {
        kind,
        state,
        model,
        sample: number(a.sample),
        rates: rates.map(rate),
        tiers: tiers.map(t => (number(t) <= 3 ? number(t) : invalid())),
        decode: a.decode === undefined ? undefined : rate(a.decode),
        prefill: a.prefill === undefined ? undefined : rate(a.prefill),
        slots: a.slots === undefined ? undefined : number(a.slots),
        queued: a.queued === undefined ? undefined : number(a.queued),
        busy: a.busy === undefined ? undefined : number(a.busy)
    }
}

export function parseGateway(value: JsonValue | undefined): GatewayStatus {
    const root = object(value),
        policy = object(root.policy),
        l = object(root.listener)
    const authority = text(policy.authority)
    if (policy.version !== (authority ? 4 : 0)) return invalid()
    const report = root.report === undefined ? undefined : object(root.report)
    const benchmarks = root.benchmarks === undefined ? undefined : object(root.benchmarks)
    const engineOrder = list(policy.engineOrder ?? undefined).map(text)
    const engines = Object.values(EngineManagerNames)
    if (
        authority &&
        (engineOrder.length !== engines.length ||
            !engines.every(engine => engineOrder.includes(engine)))
    )
        return invalid()
    const apps = policy.apps
    const protocol = l.protocol
    if (
        (protocol !== 'http' && protocol !== 'https') ||
        (!Array.isArray(apps) && !(apps === null && !authority))
    )
        return invalid()
    return {
        benchmarks: benchmarks && {
            sources: list(benchmarks.sources).map(text),
            rows: list(benchmarks.rows).map(v => {
                const r = object(v)
                const at = number(r.at)
                if (at > 8640000000000000) return invalid()
                return {
                    node: text(r.node),
                    engine: text(r.engine),
                    model: text(r.model),
                    at,
                    context: number(r.context),
                    cold: measurement(r.cold),
                    estimated: flag(r.estimated),
                    warm: measurement(r.warm),
                    prompt: measurement(r.prompt),
                    decode: measurement(r.decode),
                    fullSlots: number(r.fullSlots),
                    fullRate: measurement(r.fullRate),
                    ram: number(r.ram),
                    vram: number(r.vram)
                }
            })
        },
        activity: root.activity === undefined ? undefined : activity(root.activity),
        preview: root.preview === undefined ? undefined : retention(root.preview, true),
        report: report && {
            rows: list(report.rows ?? undefined).map(v => {
                const row = object(v)
                return { ...stats(v), value: text(row.value), label: text(row.label) }
            }),
            totals: stats(report.totals),
            incomplete: flag(report.incomplete),
            since: number(report.since),
            sources: list(report.sources ?? undefined).map(text),
            stale: list(report.stale ?? undefined).map(text)
        },
        inventory: list(root.inventory).map(value => {
            const s = object(value)
            return {
                engine: text(s.engine),
                node: text(s.node),
                models:
                    s.models === null
                        ? null
                        : Array.isArray(s.models)
                          ? s.models.map(text)
                          : invalid()
            }
        }),
        policy: {
            retention: authority
                ? retention(policy.retention)
                : { detail: 90, hourly: 365, daily: -1 },
            engineOrder,
            hidden: list(policy.hidden).map(text),
            aliases: list(policy.aliases).map(value => {
                const a = object(value)
                if (!Array.isArray(a.members) || !a.members.length) return invalid()
                return {
                    id: text(a.id),
                    name: text(a.name),
                    members: a.members.map(member => {
                        const m = object(member)
                        return { engine: text(m.engine), model: text(m.model) }
                    })
                }
            }),
            authority,
            epoch: text(policy.epoch),
            revision: number(policy.revision),
            apps: (apps ?? []).map(application)
        },
        listener: {
            protocol,
            listen: text(l.listen),
            network: text(l.network),
            enabled: flag(l.enabled),
            custom: flag(l.custom)
        },
        localRevision: number(root.localRevision),
        online: flag(root.online),
        fresh: flag(root.fresh),
        legacy: flag(root.legacy),
        expires: number(root.expires),
        certificate: text(root.certificate ?? ''),
        problem: text(root.problem ?? ''),
        secret: text(root.secret ?? '')
    }
}
