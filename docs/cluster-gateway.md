<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# Connect applications to a PAIR cluster

Run the same Cluster Edition build on the participating PAIR nodes. Use
**Overview → Add node** to pair them. Applications only need an OpenAI-compatible
client and network access to one enabled gateway. The node accepting the request
can schedule it on a different node.

## Prepare the engines

Enable an engine on each serving node and check its model list. PAIR discovers
models from the engines. An installed model may still need time to load.

* **Basalt** — Check the node's engine settings for an existing installation
  before choosing Install. PAIR checks local processes, endpoints, installation
  paths and user services. For a custom setup, expose the relevant
  `BASALT_BIN`, `BASALT_HOME`, `BASALT_CONFIG` or `BASALT_PORT` to the engine
  manager. The default discovery port is 8000. The Basalt 0.10 installer needs
  a compatible NVIDIA Blackwell GPU (compute capability 12.0 or 12.1), CUDA 13
  driver support and the required runtime tools, including uv. Weights are separate.
* **Basalt management** — An externally launched server can serve requests
  without granting PAIR control of its lifecycle. For managed upgrades and
  catalog changes, PAIR needs a supported running Linux systemd user service
  launching `basalt serve --config` with a v2 configuration. Open the serving
  node's settings to check for an update or manage models. Schedule changes
  when idle because they can restart the engine. The catalog supports verified
  single-file `.basalt` downloads. Keep at least one configured model.
* **ik-llama** — On Linux, install a compatible server as
  `~/.local/bin/ik-llama-server` and put GGUF weights in
  `~/.ik-llama/models` under the account running PAIR. Enable the engine
  and verify the discovered model before adding it to an alias.

## Configure one shared policy

1. In **Settings → Client Gateway**, choose a reliably available paired node
   as configuration authority. Select **Use this authority** on each node
   using its local settings. Verify the authority and policy revision agree.
   Gateways can continue using a cached policy for a 60-second grace period
   if contact is lost. After that they reject new requests until synchronized.
2. Set engine priority and model visibility. Group compatible implementations
   of the same model under one public alias. Check context length, tools,
   reasoning support and output behavior before grouping different variants.
   Clients select the alias and PAIR selects an eligible member.
3. Create a separate application key for each client. Grant all visible
   models or select specific public names. Recheck restricted keys after
   grouping or renaming models. Copy the key when shown and store it in the
   client's secret store. Revoke keys that are lost or no longer used.
4. Select the **gateway node**. Enable its listener, choose an unused port
   and protocol, configure the allowed network, then apply. Repeat only on
   nodes that should accept clients. Listener settings are per node. Use a
   subnet that includes the listener address and the intended clients.

Prefer HTTPS. PAIR generates a certificate for the listening IP. Use **Copy
public certificate** to install it in the client's trust store. For a custom
certificate, make sure it covers the listening IP. HTTP exposes the bearer
key and chat traffic to anyone able to observe the connection. Both protocols
require a key. Keep the listener on a trusted network.

## Verify a client

For Open WebUI, add an external OpenAI API connection using Chat Completions
and Bearer authentication. Enter the gateway URL ending in `/v1`, for example
`https://192.0.2.10:18444/v1`, and the application key. Replace the
documentation address and port with the configured listener. Leave model discovery
enabled. For a shell check with the key already supplied in the environment,
run the following against your gateway.

```sh
curl --fail --silent --show-error \
  -H "Authorization: Bearer ${PAIR_API_KEY}" \
  https://192.0.2.10:18444/v1/models
```

Pick a returned model and send a short chat. Confirm the application, engine
and serving node in **Jobs**. Direct engine URLs bypass gateway scheduling
and application attribution. Disable duplicate direct connections in the
client if you want all traffic to pass through PAIR.

If the list is empty, check engine availability, visibility and key scope.
For a model access denial, compare the requested name with the list returned
for that key. If the gateway is unavailable, check listener status, network
access and the authority's last synchronization.

## How PAIR chooses a node

PAIR compares estimated completion times where profiles are available.
It considers model residency, available or reclaimable memory, occupied slots,
reservations, queued work, input processing speed and expected output time.
An idle model that can be unloaded can make room for another model. A warm
node with a short queue can beat a cold node. Engine priority and availability
also guide routing when performance information is missing.

PAIR reevaluates work waiting at the gateway. It can move a waiting request
when another route becomes faster. Once dispatched, a request waiting inside
an engine cannot be moved by the gateway. Running jobs stay with their node.
**Overview** distinguishes queued jobs with dashed lines. **Activity** shows
engine activity, and **Benchmarks** shows measurements by node and model.

### Measurements and retention

Automatic profiling starts after a model has been loaded. PAIR waits for idle
time to run synthetic probes and yields to real work. Downloading weights alone
does not trigger a load. A new model may have incomplete measurements until
it gets an idle window. Compare warm and cold first-token time, prompt speed
and generation speed separately. Estimates can change with context length,
engine settings and concurrent load. The default idle unload interval is
15 minutes and can be adjusted per engine. A subsequent request can reload
a managed model.

**Usage** groups request metrics by application, model, engine and node.
The usage records exclude prompts, chat history and generated text. Client
and engine logging are separate. Cluster retention defaults to 90 days of
detail, 365 days of hourly summaries and indefinite daily summaries. Reducing
retention can permanently discard records. Keep node identities, application
keys, private certificates, local measurements and backups outside Git.
