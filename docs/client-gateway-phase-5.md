<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Phase 5 — Jobs and request metrics

## Read a job

A managed inference request carries the application name associated with the accepted bearer key. The desktop Jobs card shows the public model, the latest resolved native model when different, the engine used for that attempt, gateway node, execution node, state, elapsed time and available metrics. A repeated dispatch increases the attempt count on the same job. The terminal Jobs table shows the application alongside the origin, the resolved route, state and elapsed time.

Requests entering an ordinary local PAIR listener have no application key and display **Local PAIR**. Direct connections to an engine bypass PAIR. The old prototype has no named application identity. Older records without the optional detail object retain their original presentation.

## Identity and attempts

- The proxy creates a random 128-bit request ID. Managed Jobs use it as their workload ID as well. Existing local listeners keep their legacy workload IDs.
- The broker supplies the gateway identity through `originatedFrom`. The workload's initial engine and run ID stay stable for deduplication. The current execution node is `scheduledOn`. The attempt list identifies the engine that actually served the request after failover.
- The application ID survives key rotation. A separate non-secret key ID identifies the credential generation. The public model ID is the saved alias identity or the native ID. The requested display name is stored in the workload's model field.
- Attempts contain a sequence number, native model, engine, node, start and end timestamps, outcome, optional HTTP status and a closed error category. The request's terminal state counts once. Rejected authentication and catalog lookups do not generate inference jobs.

## Metric definitions

| Field | Meaning |
| --- | --- |
| Elapsed | Milliseconds since request admission, including time spent retrying. |
| First byte | Time to the first body byte of the successful response. |
| First output | Time until the first nonempty output, reasoning or tool argument field observed in a supported response. |
| First token | Time until the first nonempty streamed output delta. This measures what the gateway observes. A non-streaming response cannot establish when generation started. |
| Input, output, total and reasoning tokens | Independent values reported by the engine. An explicit zero is retained. Missing data stays absent. Reasoning is not added again to the total. |
| Generation speed | Prefer a reported rate, then reported output count divided by generation duration. Otherwise estimate from the reported output count minus one and the interval between first and last streamed output, when measurable. |

The observer follows recognized fields in OpenAI-compatible JSON, SSE, Messages, Responses, Ollama NDJSON and llama-style timing records. It skips string values without collecting generated text. It does not change stream options, infer token counts from transport chunks or force the engine to emit usage data. An engine that omits usage can leave some fields blank.

## Privacy and lifetime

Only typed metadata passes through the workload relay and broker history projection. Client IP comes from the gateway socket. It is part of the detailed record available to paired nodes, along with the non-secret key ID. The desktop bridge omits both from renderer state. Use non-sensitive application and model names because those names are visible to cluster members.

Prompts, response bodies, reasoning text, tool data, files, request headers, bearer secrets and key verifiers are excluded from job detail. Error strings are reduced to recognized categories or numeric HTTP failures. Unknown extension fields are discarded. There is no new body log or independent usage database.

Active state stays in memory. [Phase 6](client-gateway-phase-6.md) replaces the original seven-day Jobs limit with cluster retention, including rotated snapshots, and adds the Usage dashboard and backfill.

## Verification

Isolated tests cover successful, failed, retried, interrupted and cancelled requests, alias translation, fragmented streams, missing and zero counts, peer relay over pinned TLS, duplicate delivery, broker history, backup rotation and restart. Test fixtures use synthetic applications, nodes and inference data. Production clients have not been migrated.
