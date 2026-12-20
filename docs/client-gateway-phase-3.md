<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 3 — Unified model catalog

## Client behavior

Point an application at the managed gateway's base URL ending in `/v1`. Send the application's bearer key on every request. `GET /v1/models` returns a sorted OpenAI-compatible list of public names. The gateway checks the same catalog when a client sends a model in a POST. An unauthorized, hidden or unavailable name returns HTTP 403. Engine-prefixed paths return 404 on the managed listener. The separate prototype retains its old behavior until [explicit migration](client-gateway-phase-2.md).

Each request uses PAIR's current discovery data and engine-specific model inventory. Only eligible routes count. A short TCP reachability check is cached for three seconds. A local engine that supports loading on demand can advertise an installed model while idle. Downloaded files alone do not prove an engine can serve a model. A legacy node reporting only an unattributed union of models needs an upgrade.

An empty list means at least one engine reported inventory, but the application has no visible models. If no inventory can be confirmed, the list endpoint returns HTTP 503. Two gateways with the same eligible inventory and policy produce the same list. During a partition their views can differ, subject to the [60-second policy lease](client-gateway-phase-2.md).

## Settings → Client Gateway

- **Model catalog** shows the number of visible public names. Use Refresh to reload the settings view. Clients automatically see inventory changes the next time they list models.
- **Native model visibility** controls an exact ID across all engines. Hiding it also excludes those members from aliases. Identical IDs normally appear once.
- **New alias** groups one or more engine and native ID pairs across all nodes. Select the pairs explicitly. A member belongs to at most one alias. Grouping reserves the native name against direct requests across engines. Include every engine you want to serve that ID. Offline members remain editable. A newly installed model that collides with an alias name stays suppressed until the conflict is resolved.
- **Application keys** can see all visible models or only the checked entries. A new alias needs an explicit grant for selected keys. Renaming an alias retains its grants. Deleting it removes those grants and releases native names. Recreating the alias with the same spelling creates a new identity. Existing native grants can become usable again when an ID is ungrouped or shown.

## Deployment and limits

Upgrade participating services and desktop clients together. Policy version 2 adds aliases and visibility. A version 1 local policy is interpreted as having no aliases or hidden models. Older peers cannot enforce the new permissions. The prefix `@alias/` is reserved for internal grant IDs.

See [Phase 4 routing](client-gateway-phase-4.md) for configurable priority, alias translation and cross-engine retries.

Tests use isolated gateways, synthetic engines and paired control workers. They do not migrate a live client or exercise production model weights.
