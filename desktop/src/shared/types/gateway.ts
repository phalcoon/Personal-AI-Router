// SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
// SPDX-License-Identifier: Apache-2.0

export type GatewayListener = {
    listen: string
    network: string
    protocol: 'http' | 'https'
    custom: boolean
    enabled: boolean
}

export type GatewayMember = { engine: string; model: string }
export type GatewayAlias = { id: string; name: string; members: GatewayMember[] }
export type RetentionDays = { detail: number; hourly: number; daily: number }
export type UsageGroup =
    | 'application'
    | 'alias'
    | 'model'
    | 'engine'
    | 'gateway'
    | 'node'
    | 'period'
export type UsageQuery = {
    from: number
    until: number
    tier: number
    group: UsageGroup
    filter: Partial<Record<UsageGroup, string>>
}
export type UsageStats = {
    active: number
    completed: number
    failed: number
    cancelled: number
    attempts: number
    failedAttempts: number
    attemptMs: number
    input: number
    output: number
    reasoning: number
    tokens: number
    reported: number
    inputReported: number
    outputReported: number
    reasoningReported: number
    latencyMs: number
    latencySamples: number
    durationMs: number
    durationSamples: number
    rateSamples: number
    rateSum: number
}
export type UsageReport = {
    rows: (UsageStats & { value: string; label: string })[]
    totals: UsageStats
    incomplete: boolean
    stale: string[]
    sources: string[]
    since: number
}
export type ActivityFrame = {
    model: string
    state: string
    kind: 'experts' | 'weights' | 'inference'
    sample: number
    decode?: number
    prefill?: number
    busy?: number
    queued?: number
    slots?: number
    rates: number[]
    tiers: number[]
}
export type BenchmarkReport = {
    sources: string[]
    rows: {
        node: string
        engine: string
        model: string
        at: number
        context: number
        cold: number
        estimated: boolean
        warm: number
        prompt: number
        decode: number
        fullSlots: number
        fullRate: number
        ram: number
        vram: number
    }[]
}

export type GatewayCommand = {
    retention?: RetentionDays
    confirmed?: boolean
    query?: UsageQuery
    engineOrder?: string[]
    members?: GatewayMember[]
    action:
        | 'priority'
        | 'retention'
        | 'previewRetention'
        | 'usage'
        | 'benchmarks'
        | 'activity'
        | 'alias'
        | 'deleteAlias'
        | 'hide'
        | 'show'
        | 'status'
        | 'connect'
        | 'listener'
        | 'retire'
        | 'create'
        | 'edit'
        | 'rotate'
        | 'enable'
        | 'disable'
        | 'revoke'
    target?: string
    authority?: string
    revision?: number
    epoch?: string
    listener?: GatewayListener
    name?: string
    id?: string
    scope?: 'all' | 'selected'
    models?: string[]
}

export type GatewayApplication = {
    id: string
    keyId: string
    name: string
    state: 'enabled' | 'disabled' | 'revoked'
    scope: 'all' | 'selected'
    models: string[]
    lastUsed: number
}

export type GatewayStatus = {
    benchmarks?: BenchmarkReport
    activity?: ActivityFrame
    report?: UsageReport
    preview?: RetentionDays
    inventory: { engine: string; node: string; models: string[] | null }[]
    policy: {
        retention: RetentionDays
        authority: string
        epoch: string
        revision: number
        apps: GatewayApplication[]
        hidden: string[]
        engineOrder: string[]
        aliases: GatewayAlias[]
    }
    listener: GatewayListener
    localRevision: number
    online: boolean
    fresh: boolean
    legacy: boolean
    expires: number
    certificate: string
    problem: string
    secret: string
}
