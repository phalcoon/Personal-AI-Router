<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# PAIR client gateway and live inference implementation plan

**Status** — [Phase 1 contracts](client-gateway-phase-1.md), [Phase 2 gateway controls](client-gateway-phase-2.md), [Phase 3 unified catalog](client-gateway-phase-3.md), [Phase 4 routing](client-gateway-phase-4.md), [Phase 5 Jobs and metrics](client-gateway-phase-5.md), [Phase 6 usage](client-gateway-phase-6.md) and [Phase 7 activity](client-gateway-phase-7.md) implemented. [Phase 8 rollout](client-gateway-phase-8.md) passed isolated two-gateway checks for all six profiles and live Basalt streaming. The primary and Windows replica are upgraded and synchronized. Remaining live engine checks, production listener verification and client migration are pending.

## What a user should experience

An application receives a named API key and one OpenAI-compatible base URL ending in `/v1`. It needs no PAIR installation. One always-on PAIR gateway can serve all clients. Any additional PAIR installation can independently offer the same service, even without local models. Switching gateways requires only changing the base URL. The available catalog should match whenever gateways have the same policy and reachable inventory.

A request flows from the gateway through authentication, the visible catalog, engine priority, PAIR node scheduling and the existing engine proxy. The gateway owns the logical request. Jobs reports which application asked, which gateway accepted it and where it ran. Usage counts it once. Live activity reflects the executing engine.

## Starting point

- Preserve the existing native Basalt integration, automatic discovery, launch settings, autostart and existing local and paired-node routes. Verify ik-llama on a live host before claiming parity. Its location must remain configurable.
- The current opt-in HTTPS prototype lives in `services/nvpair-proxy/gateway.go`. It uses a local key file, a default engine and engine-specific paths. A live Basalt stream completed and appeared in Jobs with the gateway as origin. This establishes a working transport and workload path only.
- Keep the current deployment operational during development. No client installations, public listeners, automatic Windows listener launches, firewall changes or production restarts as part of planning. Keep host details, credentials, certificates, logs and deployment artifacts outside Git.

## Configuration ownership

| Scope | Controls |
| --- | --- |
| Cluster | Engine priority, model visibility, alias groups, application keys and permissions, retention periods |
| Individual node | Gateway on/off, HTTP or HTTPS, listen address and port, TLS certificate and key, endpoint display and copy action |
| Automatic | Eligible model inventory, node scheduling, request attribution, usage aggregation and live telemetry selection |

Use **Settings → Client Gateway** for policy and node controls. Show the target node, effective endpoint, active policy revision, synchronization state and listener errors. Keep routing and authorization in Go. Electron and the terminal client use the broker. Reuse the existing authenticated cluster channels. Client credentials grant inference access only.

## Phase 1 — Protect the working system and define contracts

- [x] **1.1** Capture the prototype's behavior with isolated tests for authenticated discovery, streaming, Jobs events, denied routes, propagation of cancellation and unchanged loopback and peer authentication. Use synthetic fixtures with two nodes, two engines and overlapping model names.
- [x] **1.2** Trace inventory, priority, reservation, workload and settings flows through the proxy, broker, scheduler, cluster manager, node settings and workload manager. Document which identifiers survive restarts and which fields are actually available per engine.
- [x] **1.3** Specify versioned records for cluster policy, node listener settings, application identity, model membership, logical requests, attempts, usage and ephemeral activity. Define capability negotiation for older nodes. Add broker contracts and typed client fixtures alongside the owning changes.
- [x] **1.4** Define an allowlist for persisted and synchronized metadata. Audit existing request, error, crash and debug paths. Add synthetic privacy markers in prompts, responses, tool arguments, files, headers and upstream error bodies. Check that they never appear in history, logs, exports or monitoring events.

**Verification** — On an isolated Linux ARM64 runner, 214 proxy, 276 broker and 40 workload store top-level tests passed. Gateway cases passed ten consecutive runs. Desktop service contracts passed. Opt-in browser and external-engine CORS checks were skipped. The active deployment was unchanged. Future usage export and synchronization paths require marker checks when implemented.

**Exit check** — A controlled stream produces one job and no content leakage. Existing PAIR clients and peer connections still work with the new gateway disabled. Review the policy synchronization and offline security design before implementing it.

## Phase 2 — Cluster policy, application keys and node listeners

- [x] **2.1** Implement persistent, revision-checked cluster policy editable from any authorized PAIR node. Reject conflicting writes with a refresh path. Synchronize snapshots and revocations on join and reconnect. Handle node removal, stale replicas, incompatible versions and single-node operation.
- [x] **2.2** Issue a separate random key for each named application. Display it once. Store and synchronize only a verifier, non-secret key ID, application ID, display name, status, scope and last-used metadata. Support enable, disable, regenerate and revoke. Rotation preserves application attribution and invalidates the old credential.
- [x] **2.3** Extend the built-in proxy with per-node enablement, address, port and HTTP/HTTPS selection. Require a bearer key on both protocols. Default new listeners to off and recommend HTTPS. Warn that HTTP exposes credentials and traffic in transit. Support generated and custom certificates with trust instructions and expiry status. Keep TLS private keys local.
- [x] **2.4** Add native settings controls, endpoint copy, bind validation and safe reconfiguration. Preserve the last working configuration on failure. Keep management, cluster and engine administration routes inaccessible to gateway clients. Remove client secrets and untrusted identity headers before forwarding.
- [x] **2.5** Add an explicit migration path for prototype users. Create replacement named credentials, verify the new route and retire the old key file and paths only at cutover. Avoid automatically granting all-model access to legacy keys.

**Exit check** — A key created on one node works on another enabled gateway. Missing, wrong, disabled, rotated and revoked keys fail on both protocols. Restart, stale-policy, port-conflict and invalid-certificate tests pass. Disabling one listener leaves all other gateways and local engine routes working.

**Offline rule** — The designated primary owns policy writes. A replica can admit new requests for up to 60 seconds from its last authenticated sync. Restart requires a fresh sync. Revocations can take up to the remaining grace period to reach disconnected nodes. A standalone installation can designate itself as primary.

## Phase 3 — One model catalog and cluster-wide aliases

- [x] **3.1** Combine inventories from online, enabled, reachable engine instances. Include installed models available for on-demand loading. Refresh on install, removal, engine toggle, node loss and reconnection. Distinguish missing inventory from an empty inventory. Do not require a local engine on a gateway.
- [x] **3.2** Deduplicate identical public IDs. Group different IDs only through manual aliases in Settings. Retain stable engine and native model identities, using node scope where needed. Support create, edit and delete, preserve offline members, and flag naming conflicts and ambiguous membership.
- [x] **3.3** Apply global visibility, then each application's all-visible or selected-model scope. Use the same authorization logic for discovery and direct inference. Hide grouped native IDs and block attempts to bypass restrictions by guessing them or using a legacy path. Preserve permissions across renames and prevent a deleted name from silently granting access to a new model.
- [x] **3.4** Expose a single `GET /v1/models`. Newly available visible models appear automatically for all-model keys. Selected-model keys require explicit grants. An alias is available while at least one permitted member is eligible.

**Exit check** — Two gateways show the same authorized list given the same inventory. Remove and restore a node without losing alias membership. Test duplicate IDs, restricted keys, hidden models, alias deletion, direct native-ID requests and newly installed models.

## Phase 4 — Engine priority, scheduling and streamed inference

- [x] **4.1** Add a reorderable engine list. Start with Basalt, ik-llama, LM Studio, llama.cpp, vLLM and Ollama. Basalt first is the agreed preference. The remaining order is an editable starting point.
- [x] **4.2** Resolve the public model to authorized, capable owners. Choose the highest-priority eligible engine, then use PAIR's existing node selection, pressure, reservations and failover within that engine. A busy eligible Basalt node retains priority over an idle lower-ranked engine. Never route to an engine that lacks the requested capability.
- [x] **4.3** Translate the model field for each attempt and preserve the public alias in client-facing model fields. Preserve streaming, tool calls, vision, reasoning options, cancellation and supported chat, completions, embeddings and responses routes. Keep native engine features intact. Validate individual capabilities per engine.
- [x] **4.4** On eligible retryable failures, exhaust permitted owners before falling back to the next eligible engine. Do not retry client validation or authorization errors, cancelled requests or streams already committed to the client. Bound attempts, release reservations and preserve one request ID across retries.

**Exit check** — Exercise two Basalt owners and a lower-priority alternative. Verify load distribution, priority edits, stale inventory, engine loss, gateway-only operation and a mid-stream disconnect. No duplicate output, leaked reservations or unauthorized fallback. Run a live ik-llama case when its host is available.

## Phase 5 — Application-aware Jobs and privacy-safe metrics

- [x] **5.1** Propagate authenticated application ID and name from the gateway. Show application, requested alias, resolved model, engine, gateway, execution node, status and elapsed time in Jobs across the cluster. Distinguish local PAIR traffic from named applications. Direct engine traffic bypassing PAIR cannot be attributed to a gateway key.
- [x] **5.2** Record one logical request with separate attempt metadata. Capture connection metadata such as timestamps, request ID, client IP subject to retention, non-secret key ID, routing IDs, outcome and sanitized error codes. Avoid free-form upstream error text.
- [x] **5.3** Measure first output latency, elapsed time, generation speed and reported input, output, total and reasoning token counts where available. Handle streaming and ordinary responses. Distinguish first byte from first token, missing values from zero and transport chunks from tokens. Avoid buffering generated content for metrics.
- [x] **5.4** Restrict persisted records to approved metadata. Exclude chat context, prompts, responses, reasoning text, tool data, attachments, raw bodies, passwords, authorization headers and API secrets. Apply the same rule to diagnostics, temporary files, synchronization and backups. Keep transient inference data only as needed to route the request.

**Exit check** — Compare streaming, non-streaming, failed, cancelled and retried requests across two nodes. Verify one logical job, correct application and execution identity, accurate nullable metrics and no privacy markers in persisted or synchronized data.

## Phase 6 — Cluster usage dashboard and retention

- [x] **6.1** Make the ingress gateway authoritative for each logical request. Deduplicate replicated events by stable origin and request ID. Track failed attempts separately from application request totals. For node and engine costs, record actual measured work per attempt without adding it twice.
- [x] **6.2** Persist local usage, synchronize incremental updates and backfill after outages. Make restarts and repeated synchronization idempotent. Mark incomplete periods and stale nodes. Use time buckets with explicit time zone handling. Retain summaries independently of detailed history.
- [x] **6.3** Add a **Usage** tab with date filters and drill-down by application, alias, native model, engine, gateway and execution node. Include active, successful, failed and cancelled requests, token totals, throughput, first-token latency and duration. Show coverage when token counts are missing.
- [x] **6.4** Add cluster-wide retention controls with independent finite, indefinite and disabled options. Roll up before deleting detail. Apply expiry to Jobs history, replicas and reconnects so expired detail cannot return. Preview deletions before shortening retention.

| Record | Initial retention |
| --- | --- |
| Active job state | Until completion |
| Individual request metadata | 90 days |
| Hourly aggregates | 1 year |
| Daily aggregates | Indefinitely |
| Chat or inference content | Never retained |

**Exit check** — Replay out-of-order and duplicate records, disconnect a gateway and reconnect after an expiry boundary. Verify counts against a known workload, simulate the retention windows with a test clock and confirm disabled history stays disabled after restart.

## Phase 7 — Basalt-inspired live activity across PAIR

- [x] **7.1** Build an engine capability matrix and a bounded, ephemeral telemetry stream per executing node, engine and model. Reuse Basalt's state stream for expert or weight activity where available. Subscribe only to needed numeric fields. Keep live maps out of usage history.
- [x] **7.2** Match the observed console layout with decode and prefill rates, small rolling graphs, slot counts and a dense hexagonal activity map. Use PAIR charcoal, graphite and NVIDIA green, brighter lime for busy cells and restrained highlights for peaks. Preserve the slow idle sweep for unloaded models and distinguish it from activity.
- [x] **7.3** Label each mode accurately. Expert mode uses measured routing activity with relative brightness and fading. Weight mode uses reported placement or activity. Inference mode uses measured request, throughput and hardware signals. Show unavailable and stale states. Never present synthetic cell movement as observed reasoning or expert routing.
- [x] **7.4** Provide compact node maps, expanded engine details, a multi-node view and full-screen monitoring. Link Jobs to the relevant engine view and indicate shared activity when several jobs overlap. Respect reduced motion, suspend hidden rendering and cap refresh and network costs.

**Exit check** — Compare idle, loading, active and completed states against a real Basalt stream. Verify dense models, engines with limited telemetry, concurrent jobs, offline nodes and reduced motion. Measure rendering and inference overhead with the dashboard open and closed.

## Phase 8 — Integration, migration and release

- [x] **8.1** Run focused Go suites, cross-process tests, service contract checks, desktop type checking, lint, unit and UI tests. Exercise Linux ARM64 and AMD64, Windows and mixed-version cluster behavior. Use isolated test environments to avoid repeated Windows firewall prompts.
- [ ] **8.2** Verify Basalt, ik-llama, LM Studio, llama.cpp, vLLM and Ollama against a published capability matrix. Record any unavailable live engines as unverified. Check model discovery, alias routing, streaming, application attribution and appropriate visualization on each.
- [ ] **8.3** Back up binaries and configuration privately. Stage one gateway, validate with a synthetic application, then test a second gateway with the same key. Prove rollback without re-enabling revoked keys or restoring expired history. Coordinate service restarts and client cutover separately.
- [x] **8.4** Document setup, certificate trust, HTTP risks, key rotation, alias behavior, retention, troubleshooting and recovery. Update the affected service specs, generated contracts and user documentation. Check the final diff for private information before any publication.

**Release demonstration** — Configure an application once and switch only its base URL between two enabled PAIR nodes. Both show the same allowed models. A streamed alias request prefers Basalt, uses normal node scheduling, appears under the application in Jobs, updates Usage once and animates the executing node. Revoke the key and repeat the denial on both nodes. Confirm that no chat content was retained.

## Work order

Begin with 1.1 through 1.4. Policy and catalog work precede routing. The Jobs and Usage views depend on stable request IDs and metric definitions. Live visualization can begin with recorded numeric fixtures after Phase 1 while the gateway is built. Production cutover waits for integration and privacy checks. No external client changes are needed to start development.
