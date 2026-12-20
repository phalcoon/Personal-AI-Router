<!--
SPDX-FileCopyrightText: Copyright (c) 2026 NVIDIA CORPORATION & AFFILIATES. All rights reserved.
SPDX-License-Identifier: Apache-2.0
-->

# PAIR Cluster Edition — Basalt integration and multi-node routing

[![License](https://img.shields.io/badge/license-Apache--2.0-blue.svg)](LICENSE)
[![Security Policy](https://img.shields.io/badge/security-policy-green.svg)](SECURITY.md)

**Manage [Basalt](https://github.com/jesdga95/basalt) from the PAIR desktop
and share its models through one OpenAI-compatible endpoint.** This community
fork of NVIDIA Personal AI Router lets you run Basalt on a DGX Spark, manage
it from a Windows PC, and route requests across both machines.

[Build this fork](#quick-start) · [Set up Basalt](docs/cluster-gateway.md#prepare-the-engines) · [Connect a client](docs/cluster-gateway.md#verify-a-client)

## Basalt in PAIR

- **Discover or install Basalt.** PAIR detects existing servers, lists their
  models automatically and offers installation on compatible systems.
- **Manage a remote server.** Edit launch settings, apply Basalt updates,
  and download or remove models from the desktop. These controls require a
  [supported Linux user service](docs/cluster-gateway.md#prepare-the-engines).
- **Watch inference live.** See active slots and queue depth, follow each
  request from the application to the serving node, and view expert activity
  when Basalt reports it.

## What else this fork adds

| Feature | What you can do |
| --- | --- |
| Shared gateway | Point clients at any enabled PAIR gateway. Give each application its own key and control which models it can use. |
| Model aliases | Group compatible models across engines and nodes under one name, including Linux ik-llama models. |
| Automatic benchmarks | Compare cold and warm first-token times, prompt processing and generation speed by model and node. |
| Queue-aware routing | Compare estimated finish times and move waiting requests to a faster node before dispatch. |
| Usage tracking | Review usage by application, model, engine and node without saving chat content in usage records. |

> **Installing Cluster Edition 1.3.0?** Build this branch on each PAIR node.
> NVIDIA's upstream installers do not include these features. Client
> applications can use the [gateway](docs/cluster-gateway.md) without installing PAIR.

## How PAIR works

NVIDIA Personal AI Router (PAIR), shown as **NVIDIA PAIR** once installed, is a
local inference router for a group of compatible computers on the same network. It discovers participating nodes,
manages supported inference engines, and presents local proxy endpoints for
Ollama-compatible, OpenAI-compatible, and Anthropic Messages API requests.
Independent requests can be routed to eligible nodes according to engine
availability, model availability, and current workload.

PAIR is useful for concurrent local workloads such as multi-agent applications.
Prompts and responses are intended to remain on the local network when every
configured client, model source, engine, and node is local.

> PAIR routes each independent request to one node. It does **not** pool GPU
> memory, combine GPUs into a larger logical GPU, shard one model across
> machines, or split an in-flight inference request between nodes.

![Two paired machines in PAIR's Overview. Requests arrive on one and are routed
across both, with each node reporting live GPU and memory use.](assets/pair-demo.gif)

*Two paired machines: requests arrive on one, run on whichever node suits each
one, and both report live GPU and memory use throughout.
[Watch the full clip](assets/pair-demo.mp4).*

## What is supported

| | |
| --- | --- |
| **Operating systems** | Windows 11; Linux; macOS |
| **Architectures** | x64 and arm64 on all three. Windows on ARM is experimental. |
| **Installers** | Windows `.exe`; Linux `.deb`; macOS `.dmg`. On other Linux distributions, [build from source](docs/building.mdx). |
| **Mixing nodes** | Windows, Linux, and macOS nodes can all be paired with each other |
| **Inference engines** | Ollama, LM Studio, llama.cpp, vLLM (Linux with an NVIDIA GPU, or Apple Silicon macOS), Basalt on compatible NVIDIA systems, and ik-llama on Linux |

**PAIR running on a machine does not mean an engine will.** PAIR itself runs on
any supported Windows, Linux, or macOS machine. Each engine sets its own requirements
for the operating system, GPU, and drivers, and each model needs enough memory to
load. Whether a particular engine and model work on a particular machine is
between that engine and that machine, so check the engine's own documentation
before assuming a node can serve a model. A node only becomes a candidate for a
request once it is actually running a compatible engine, and PAIR prefers the
nodes it already knows hold the model.

## Quick start

Install Git, Node.js 25.5 or newer, Go 1.25 or newer, and jq. From the
root of **this fork**, run the following to start the desktop and its services.

```sh
cd desktop
npm ci
npm start
```

For headless nodes, see [building the services](docs/building.mdx#build-the-services-alone)
and the [terminal interface](docs/terminal-interface.mdx). Use the same fork
checkout in place of any upstream clone in those instructions. Pair the nodes
before [setting up the gateway](docs/cluster-gateway.md).

### Download an upstream release

A released installer is signed, sets up the background services and the desktop
application together, and adds the firewall rules PAIR needs on Windows. It also
tells you when a newer release exists and installs it on your say-so from
**Settings → Service**. A build you make yourself is unsigned and checks no
update feed, so you would upgrade it by pulling and rebuilding.

Download PAIR from the
[GitHub releases page](https://github.com/NVIDIA/Personal-AI-Router/releases).
Release downloads include:

- a Windows installer;
- a Debian package for Linux; and
- a macOS disk image.

**On Windows and macOS,** double-click the download and follow the installer's
usual prompts — on macOS that means dragging **NVIDIA PAIR** to your
**Applications** folder.

**On Linux,** install the package from the directory you downloaded it into:

```bash
sudo apt install ./NVPAIR-Setup-*.deb
```

If you have kept more than one PAIR package in that directory, install the one
you want by its full filename instead.

### Run it

- **Open PAIR** the way you would any application — the Start menu on Windows,
  Launchpad or the Applications folder on macOS, your applications list on Linux.
  On a machine with no desktop environment, drive it from the
  [terminal interface](docs/terminal-interface.mdx) instead, which starts the same
  background services and gives you a full-screen view in the terminal.

- **Let it finish starting.** **Overview** shows this machine once the services
  are up. If it stays on **Starting service...** or **Fetching nodes**, open
  **Settings → Service** and read the status there.

- **Get an engine running.** On the node's card, open **Engine settings** and
  select **Install** next to Ollama, LM Studio, llama.cpp, or (on Linux or Apple Silicon macOS) vLLM. PAIR downloads and
  sets the engine up for you, so nothing needs to be in place beforehand.

  ![The Install engines dialog with Ollama downloading, reporting progress as it installs.](docs/assets/onboarding/engine-lifecycle/01-engine-installing.png)

- **Add a model.** Select **Add model** on the same card and download one.
  `qwen4:12b` is used for this example; it can be replaced with a model of your
  choice. llama.cpp populates this list from popular GGUF repositories on
  Hugging Face. Type to filter the list, or press Enter to search the wider
  public catalog. Its exact IDs include the repository and quantization, such
  as `ggml-org/gemma-3-1b-it-GGUF:Q4_K_M`.
  When installing or turning on vLLM without a saved model, choose a downloaded
  model in the picker or select **Add model**. Canceling the picker turns vLLM off.

  ![A node card with its engine expanded, one model pulling and the Add model button beside the list.](docs/assets/onboarding/getting-started/07-add-model.png)

- **Send a request.** Two equally good options:

  - **Let PAIR generate the traffic.** Select **Test** on
    **Settings → Service** and PAIR sends a minute of inference through the same
    path, so you can watch the jobs appear without writing anything.

    ![Overview during a test run, with jobs in flight across both machines in the cluster.](docs/assets/onboarding/getting-started/12-demo-traffic.png)

  - **Send one yourself.** Use the `curl` call below. The job then appears under
    **Jobs**, naming the node that served it.

With Ollama on its default port, this runs as written:

```bash
curl http://127.0.0.1:11434/v1/chat/completions \
  -H "Content-Type: application/json" \
  -d '{"model":"qwen4:12b","messages":[{"role":"user","content":"In one sentence, what does a router do?"}]}'
```

The reply is ordinary OpenAI-shaped JSON, abbreviated here:

```json
{
  "object": "chat.completion",
  "model": "qwen4:12b",
  "choices": [
    {
      "message": {
        "role": "assistant",
        "content": "A router decides where each incoming message should go and forwards it there."
      },
      "finish_reason": "stop"
    }
  ]
}
```

If you changed a port, or you are using LM Studio or llama.cpp rather than
Ollama, copy the URL from **Endpoints → API endpoints** instead of assuming the
one above. The copied URL includes `/v1`, ready for Hermes and other
OpenAI-compatible clients. Append `/chat/completions` for the request above.

That is a single machine working. To route across machines, pair a second one
from **Settings → Cluster** and repeat the engine and model steps there. The
inviting machine shows a six-digit PIN, and you enter that PIN on the machine you
invited.

![The six-digit pairing PIN on the inviting machine beside the Cluster invitation modal on the machine being invited.](docs/assets/onboarding/getting-started/04-pairing-pin.png)

The [Getting Started Guide](docs/getting-started.mdx) covers the same ground in
detail, plus pairing, ports, and connecting your own applications.

## Uninstalling

Removing PAIR and removing your data are separate steps, and the default is to
keep your data.

**Windows.** Uninstall from Apps & features, or the Start menu entry. The
uninstaller stops PAIR, removes its firewall rules, and asks whether to delete
your data. Decline and it stays; accept and it is removed.

**Linux.** `sudo apt remove nvpair` uninstalls the application and keeps your
data. Use `sudo apt purge nvpair` to remove the data as well. Run
`dpkg -l | grep -i pair` first if you need to confirm the installed package name.
Purging also removes a PAIR-installed LM Studio daemon, even after an earlier
`apt remove`. Downloaded models and independently installed copies of LM Studio
stay on disk. If PAIR recognizes its ownership record but cannot safely remove
the runtime, it prints a warning and keeps the record for a future reinstall.

**macOS.** Run the uninstaller that ships inside the app bundle. It stops PAIR,
removes its firewall rules, unregisters its privileged helper, and then removes
the application:

```bash
sudo "/Applications/NVIDIA PAIR.app/Contents/Resources/installer-tools/uninstall-macos.sh"
```

An install from before the app was renamed is still called `PAIR.app`; use
`/Applications/PAIR.app` in the path instead. Add `--purge` to remove your data
as well. Dragging PAIR to the Trash instead
leaves the privileged helper registered, so use the uninstaller.

Your data means settings, logs, cluster identity and certificates, and any engine
PAIR installed for you. An engine the uninstaller cannot remove — one still
holding a file open, say — is left in place rather than stopping the uninstall;
remove it with its own uninstaller. **Model weights are not touched** — they live in the
engine's own storage (`~/.ollama`, `~/.llamacpp`, `~/.lmstudio/models`, `~/.cache/huggingface`), so
removing PAIR does not delete the models you downloaded. Delete those through the
engine, or by removing its directory. An engine you installed yourself is also
left alone.

**To clear your data without uninstalling,** use **Settings → Service → Reset app
data**. It removes the same set — settings, logs, cluster identity and
certificates, and PAIR-installed engines — then restarts the application as if it
were newly installed. Model libraries are left alone here too. This is the quickest
way to start over after a broken cluster or a bad engine install.

If this machine belongs to a cluster, deal with membership too — otherwise the
other nodes keep listing it as a member. You have two options:

- **Leave from this machine** before uninstalling: **Settings → Cluster →
  Leave**, or press `l` on the terminal interface's **Nodes** tab and confirm
  with `y`.
- **Remove it from another node**, which any member can do from
  **Settings → Cluster** by removing that node from the list.

The second option works after the fact as well, so forgetting to leave first is
recoverable.

## Documentation

If you are new to PAIR, reading in this order will get you productive fastest.
Each entry assumes the ones before it.

1. **[Overview](docs/overview.mdx)** — what PAIR does and how its pieces fit
   together. Start here so the vocabulary in every other document makes sense.
2. **[Getting started](docs/getting-started.mdx)** — install it, pair two
   machines, prepare a model, and send a first request. This is the only document
   most users need. When you update, **[Release notes](docs/release-notes.mdx)**
   lists what changed and the **[Upgrade guide](docs/upgrade-guide.mdx)** covers
   any steps the update needs.
3. **[Managing engines](docs/engine-lifecycle.mdx)** — install, start, stop, and
   update engines on this machine or a paired one, remove local engines, and
   see what PAIR restores on relaunch.
4. **[Engine settings](docs/engine-settings.mdx)** — change an engine's ports and
   its launch command, on this machine or a paired one, and give a browser access
   to your models.
5. **[Terminal interface](docs/terminal-interface.mdx)** — the same tasks from a
   terminal, for a machine with no desktop environment. Skip it if every machine
   you run has a desktop.
6. **[Troubleshooting](docs/troubleshooting.mdx)** — worth skimming once before
   you need it, so you know where the diagnostics live. Alongside it,
   **[Known issues](docs/known-issues.mdx)** lists the significant limitations we
   are already aware of, and
   **[Collecting and sanitizing logs](docs/log-collection.mdx)** covers preparing
   a log you can share.
7. **[Architecture](docs/architecture.mdx)** — the process model, how a request is
   routed, and where the trust boundaries are. Read this before changing
   anything, or if you want to know why PAIR behaves the way it does.
8. **[Building and running](docs/building.mdx)** — prerequisites, building from
   source, running the services without the desktop application, and writing
   your own client against the JSON-RPC API.
9. **[Developer guide](docs/developing.mdx)** — read this before contributing:
   where the code lives, how a change travels through the layers, and the
   conventions the project enforces.

Component references, for when you already know what you are looking for:

- [Services](services/readme.md) — the background services, and from there each
  component's own reference
- [Desktop application](desktop/README.md) — working in the application, and from
  there its architecture, contracts, and CLI documentation

## Upstream releases

See the [releases page](https://github.com/NVIDIA/Personal-AI-Router/releases)
for what changed in each release.

## Upstream roadmap

This checklist reflects the upstream project at the fork point. Cluster
Edition already includes cross-engine routing, request queuing and
clients without local engines. See the [gateway guide](docs/cluster-gateway.md)
for the behavior of this build.

### Platform support

- [ ] Full support for Windows ARM64 systems.
- [ ] DGX Station support.

### Engines and integrations

- [x] llama.cpp support.
- [x] vLLM support.
- [ ] EXO support.
- [ ] ComfyUI integration.
- [ ] Unsloth support.
- [ ] Tailscale integration.

### Routing and clusters

- [ ] Route OpenAI-compatible API requests across different inference engines.
- [ ] Inference request queuing.
- [ ] Increase number of scheduler variables for better QoS.
- [ ] A "cluster as a node" view.
- [ ] KV cache-aware scheduling.

### Usability and reliability

- [ ] Requester-only clients that send work without hosting an inference engine.
- [ ] Launch PAIR automatically on system startup.
- [x] Configure engine launch options and environment variables from PAIR.
- [ ] Stability and reliability improvements informed by real-world use.

Use the [upstream issue tracker](https://github.com/NVIDIA/Personal-AI-Router/issues)
for upstream features. Report fork-specific problems in this fork and
remove private addresses, keys, prompts and node identifiers from examples.

## Development Team

NVIDIA team members working on PAIR:

| Name | GitHub | Role |
| --- | --- | --- |
| Terve | [@Terve-RT](https://github.com/Terve-RT) | PAIR Developer - Community Lead |
| Chris Kelsey | [@ckelseynv](https://github.com/ckelseynv) | PAIR Developer - UI/UX Lead |
| Sherief Farouk | [@sherief-nv](https://github.com/sherief-nv) | PAIR Developer - Scheduling, Team Lead |
| Preston Goode | [@nv-pgoode](https://github.com/nv-pgoode) | PAIR Developer - Engine Management Lead |
| Rithik Verma | [@nvrithik](https://github.com/nvrithik) | PAIR Developer |
| Ambrish Dantrey | [@adantrey](https://github.com/adantrey) | PAIR Engineering Manager |
| Seth Schneider | [@NV-sschneider](https://github.com/NV-sschneider) | PAIR Product Manager |

## Contributing and governance

- [Contributing](CONTRIBUTING.md)
- [Code of Conduct](CODE_OF_CONDUCT.md)
- [Governance](GOVERNANCE.md)

## Support

See [SUPPORT.md](SUPPORT.md) for public support channels and scope.

## Security

PAIR includes local HTTP endpoints, LAN discovery, a PIN-based trust bootstrap,
and cluster networking. Read [SECURITY.md](SECURITY.md) before deploying it on
an untrusted or shared network. Do not report vulnerabilities in a public issue.

## License

This project is licensed under the [Apache License 2.0](LICENSE). See
[Third-Party Software Notices](THIRD_PARTY_NOTICES.md) for bundled dependencies.
Inference engines, models, and other software used with PAIR may have separate terms.
