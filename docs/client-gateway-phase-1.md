<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Client gateway foundation

[Implementation plan](client-gateway-implementation-plan.md) · Phase 1 engineering record

The tests and workload privacy filters in this phase cover the existing prototype. The v1 contracts below describe subsequent work. They do not add public methods, settings, key replication or a unified endpoint to the running product.

## Current path and ownership

| Stage | Source under services | Boundary |
| --- | --- | --- |
| Admission | nvpair-proxy/gateway.go | An optional private-address HTTPS listener checks the source network, bearer key and allowed method/path. The first configured engine handles the unprefixed path. A configured engine prefix chooses a separate facade. Client credentials and custom headers are removed before routing. |
| Inventory | nvpair-ui-broker/modelrequest.go, nvpair-proxy/discovery.go, shared/engines/engines.go | Broker discovery carries per-engine node IDs and model strings. The local requestable inventory path also carries enabled intent for load-on-request profiles. Unknown, disabled and known-empty must stay distinct. |
| Catalog | nvpair-proxy/engines.go and proxy.go | serveModelList merges lists within one engine by ID. resolveCandidates uses advertised inventory for model-bearing requests. A list returned by an upstream alone does not establish ownership. |
| Scheduling | nvpair-job-scheduler/spec.md §7, nvpair-proxy/proxy.go | Scheduler priority snapshots carry pending and GPU pressure. reserveCandidate adds process-wide reservations within the eligible set. Explicit eligible selections retain their existing precedence within an engine. Release or move reservations on cancellation and retry. |
| Transport | nvpair-proxy/ingress.go and facade.go | Loopback plaintext and pinned cluster mTLS remain independent of the gateway. Peer ingress is terminal and serves the local engine. Client keys never authorize peer actions. |
| Jobs | nvpair-proxy/proxy.go, nvpair-ui-broker/broker.go, nvpair-workload-manager/manager.go | Admission emits submitted. Placement updates may repeat while queued. Commit emits started. One completed or errored event ends the job, including cancellation. routeProxyWorkload stamps origin. The broker merges, notifies and forwards to the workload manager for peer broadcast and replay. |
| History | nvpair-ui-broker/workloadstore | The current store keys by origin, engine, run ID and local ID. It persists authoritative terminal jobs with a seven-day, 10,000-record default and three rotations. This is a Jobs cache. Phase 6 must explicitly reconcile its limits with the longer usage policy. |
| Settings and trust | nvpair-node-settings/spec.md, nvpair-cluster-manager/spec.md, nvpair-ui-broker/enginesettings.go | Node settings are local. Cluster manager owns membership and pins. Broker has revision-checked engine settings and recovery. Those revisions cannot substitute for a cluster policy revision. |

### Inventory and telemetry evidence

All six profiles classify OpenAI model listing, chat completions, completions, embeddings and responses. Classification is a routing capability. Validate actual model and backend support individually before using tools, images or reasoning options.

| Profile | Current evidence | Remaining verification |
| --- | --- | --- |
| Basalt | Exact IDs, OpenAI list and streaming, messages and token counting routes. The observed console reports slots, prefill, decode and optional expert or weight maps. | Validate optional numeric fields across model types. Do not subscribe to console logs. |
| ikllama | Exact IDs, OpenAI list and native completion route. Tests use a synthetic server. | Live server, inventory refresh, streaming, usage reports and CPU-only execution. |
| lmstudio | Exact IDs, OpenAI list and messages route. | Per-model usage and load behavior. |
| llamacpp | Exact IDs. OpenAI listing uses the native /models inventory. | Router versus single-model inventory and optional telemetry. |
| vllm | Exact IDs and broker-fed requestable models with explicit load-on-request preparation. | Preserve preparation cancellation and verify usage fields. |
| ollama | Native tags and show, implicit latest tag matching, OpenAI list IDs preserved verbatim. | Test canonical collisions before merging across engines. |

The portable proxy completion event has status, duration and optional time to first byte. It has no universal token, expert, reasoning or first-token signal. Missing observations stay null. Packets and stream chunks cannot stand in for tokens.

## Version 1 contracts for subsequent phases

Use closed, typed records with a required integer schema version. Reject unknown major versions for security decisions. IDs are opaque strings. UTC timestamps use Unix milliseconds. Elapsed durations use monotonic measurements in milliseconds. Validate all fields before persistence or fan-out. Each owning phase adds Go wire types, positive and negative fixtures, broker handlers, typed desktop and terminal consumers and generated service checks together.

| Record | Required fields and invariants |
| --- | --- |
| ClusterPolicy | clusterId, authorityNodeId, epoch, revision, engineOrder, visibility, aliases, applications, retention. Engine order is a permutation of supported canonical engine IDs, initially Basalt first. Concurrent writes carry expected epoch and revision plus an idempotent operation ID. |
| NodeListener | nodeId, revision, enabled, protocol, bindAddress, port, certificateRef. Default off. HTTP and HTTPS both require credentials. Only local storage resolves certificateRef. Report actual bound state separately from desired state. |
| Application | applicationId, name, keyId, generation, status, scope, allowedPublicModelIds. Scope is all-visible or selected. Empty selected denies everything. Store a verifier only in authenticated backend policy material. Exclude it from client projections, usage and logs. Track last use separately from policy revision. |
| PublicModel | publicModelId, displayId, visible, members. Member identity uses engine and native ID with optional stable node ID. A rename keeps the publicModelId. Deletion retires it. Grouped members cannot be requested directly. Dynamic availability is separate from saved membership. |
| LogicalRequest | requestId, gatewayNodeId, applicationId, keyId, publicModelId, requestedName, createdAt, state, seq. Mint once at admission. Optional connection IP belongs in retained detail only. Terminal state includes completedAt and a closed error code when applicable. |
| Attempt | requestId, attemptNumber, engine, executionNodeId, nativeModelId, startedAt, endedAt, outcome. Only one committed stream. Never retry after commit. The gateway owns the authoritative terminal outcome. |
| Usage | gatewayNodeId, requestId, revision, outcome, elapsedMs, optional firstByteMs, firstTokenMs, inputTokens, outputTokens, reasoningTokens and generationMs. Aggregate per origin and UTC bucket with versioned replacements. Count one logical request and attribute measured attempt costs separately. Exclude client IP and key material from aggregates. |
| Activity | nodeId, engine, modelId, sampleTime, sequence, expiry, mode, optional numeric rates, slots, tier counts and bounded numeric cells. Drop stale samples. In-memory only. Do not assign shared engine activity to one job. |
| Retention | Independent detail, hourly and daily modes of disabled, finite or indefinite. Finite requires positive days. Initial values are 90 days, 365 days and indefinite. Track deletion boundaries so a stale peer cannot restore expired records. |

**Identity review.** The node UUID persists across normal restarts. Re-pairing or identity reset requires revalidation. A proxy runId changes at process start. Local request counters reset and can collide across facades. Seq orders events only within one workload. Preserve the legacy tuple for existing clients. Introduce a gateway-generated requestId independent of engine, so a retry across engines never creates a second logical usage record. Keep applicationId stable across key rotation. Avoid addresses and display names as identifiers.

### Policy synchronization proposal for Phase 2 review

1. A standalone node manages its own policy. On cluster setup explicitly designate one existing member as the initial policy authority. An authorized editor on any node sends revision-checked operations through authenticated backend channels. A client bearer key confers no management permissions.
2. The authority durably commits a new revision before acknowledgement. Replicas install complete validated snapshots atomically. Revocations invalidate older generations immediately on receipt. Check current membership and epoch before applying updates. Refuse divergent writes or rollback to an older revision.
3. Proposed initial maximum disconnected authorization window is 60 seconds from the last authenticated freshness confirmation, measured locally using a monotonic clock. Push changes immediately. Stop new admissions after expiry. Restart, reconnect, removal or a known revision gap invalidates cached authorization until refreshed. A disconnected node cannot guarantee immediate revocation. Existing streams may finish unless separately cancelled.
4. A single authority trades availability for simple conflict handling. Keep it on the always-on gateway by default. Require explicit, fenced authority transfer with a new epoch. Never elect independent writers during a partition. Resolve transfer and recovery procedures before enabling replication.
5. Negotiate supported policy, request and activity versions through the broker and authenticated peers. Incompatible nodes cannot act as managed gateways. They may remain engine targets under existing trust and capability rules. Omit unsupported optional metrics. Never silently revert to a legacy unrestricted listener.
6. Suggested broker operations are read policy projection, apply revision, issue or rotate key, read or apply local listener and subscribe to status. One-time credential delivery must bypass ordinary request logging, operation journals and replay. Add no RPC until its producer, consumer and redaction tests ship together.

## Privacy review and regression gates

- The approved current Jobs fields are id, model, engine, runId, state, originatedFrom, scheduledOn, createdAt, startedAt, completedAt, error, requesterId and seq. Identity fields contain identifiers only. A typed projection strips extra envelope and payload fields before local broadcast, peer fan-out and history restore. Only recognized error categories and numeric HTTP failure codes survive. Newly added fields require explicit review.
- Gateway request and response bodies remain transient. Synthetic markers exercise system and user content, tool and file data, authorization, cookies, generated and reasoning output, upstream error bodies and malformed transport diagnostics. Test the real proxy handler over loopback TLS with a simulated private source, two engines and two nodes. Check job sequencing, client delivery, cancellation, debug logs and RPC frames.
- Check broker live replay, peer ingestion, primary history, rotated checkpoints and restart separately. Loading a legacy file filters the in-memory projection. Existing files and old backups are not retroactively erased. Broker stderr can spill to disk, so suppress raw gateway server and reverse-proxy diagnostics at source. Control-plane panic handling remains separate from inference. Do not enable body tracing or attach process dumps to exports.
- The current prototype still uses local plaintext bearer keys at rest. Migrate explicitly in Phase 2. Metadata filters do not sanitize arbitrary secrets deliberately placed in permitted identifiers. Before exporting metrics, add the same marker tests to the new exporter and synchronization paths. There is no usage exporter in Phase 1.

### Repeatable verification

Use disposable user configuration directories and synthetic inputs. Run Go tests in nvpair-proxy, nvpair-ui-broker and its workloadstore package. A cross-compiled test runner can set NVPAIR_TEST_PROXY_BINARY to the matching staged executable for the subprocess test. Run the desktop service-contracts check. Keep browser and live-engine CORS tests marked unverified unless those opt-in fixtures run. No production proxy, credential file or listener is required.
