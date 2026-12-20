<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 6 — Cluster usage and history

Open **Usage** in the desktop app. The initial view groups the last seven UTC
calendar dates by application using daily summaries. Dates include both endpoints.
Select a row label to filter by its stable identity and move to the next grouping.
Remove a filter with its × button. Group by period for a day or hour breakdown.
Each query reads one tier, so overlapping history never adds to the totals twice.

## Counting and coverage

- The ingress broker counts a terminal request once using its origin and request ID.
  It attributes the outcome, reported tokens and end-to-end measurements to the
  final destination. A retry contributes an attempt and measured elapsed time at
  the engine, native model and execution node that handled it. A failed attempt
  does not turn a successful request into a failed request.
- Completion time determines the UTC bucket. Active Jobs use their creation time
  and remain in memory. Records without Phase 5 metrics cannot supply counts.
- Speed, first-token latency and duration use arithmetic means over the samples
  available for that metric. Missing token counts appear as a dash. Coverage
  compares requests reporting a total with all finished requests.
- Reports flag partial coverage before the latest source start or retention
  boundary, during backfill and when a source has missed 30 seconds of updates.
  The table displays up to 1,000 groups. Totals include all matching groups.

## Storage and synchronization

The broker saves a private atomic usage snapshot alongside Jobs history.
It stores dimensions, counters, timestamps, source cursors and local deduplication
digests. It excludes IP addresses, key identifiers, prompts, outputs, reasoning
text, tools, attachments and headers. The separate Jobs store keeps the
[approved connection metadata](client-gateway-phase-5.md) while detail is enabled.

Each enrolled broker polls paired origins every ten seconds through the authenticated
settings relay. A page contains up to 128 absolute, versioned records from its
own origin. Peers check the pin and policy revision, replace older values and
ignore a late page whose starting cursor has already advanced. A replacement
source generation restarts that origin's backfill. A request-level record groups
metrics with the same completion millisecond and dimensions. Backfill restores
Usage metrics independently of the existing live Jobs replay mechanism.

Dirty snapshots normally flush on the ten-second maintenance cycle and on
graceful shutdown. The broker replays saved local terminal Jobs on startup.
When detail is off it flushes summaries on completion and persists only a time
boundary for deduplication. An abrupt loss of power may lose events that reached
neither durable snapshot. Snapshot size and rewrite cost grow with retained history.

## Cluster settings

Use **Settings → Client Gateway → Cluster history**. Each tier accepts 1–36,500
days, **Forever** or **Off**. The defaults are 90 days of Jobs and request
metadata, 365 days of hourly summaries and daily summaries forever.
Hourly and daily cutoffs retain the entire UTC bucket crossing the boundary.

**Preview changes** estimates removals from the current node's synchronized
history. Other nodes can have additional records. **Confirm cluster change**
submits a revision-checked policy update to the authority. Each node applies
the cutoff on synchronization and rewrites Jobs backup rotations. Extending a
window cannot restore previously expired records. Turning off a tier clears it
even on a node that missed the change and rejoins after re-enablement.

Policy v4 migrates existing v3 settings with the defaults. Upgrade the broker,
proxy, settings relay and desktop together during the planned rollout. This
phase does not change listeners or provision a new client endpoint.
