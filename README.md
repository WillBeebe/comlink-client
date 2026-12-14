# Comlink Client *(Deprecated — Moved to `WillBeebe/comlink`)*

> **Notice:** Comlink's client, exchange server, Elixir/OTP switch, Python adapters, and examples are now unified in the canonical open-source Apache-2.0 repository: **[github.com/WillBeebe/comlink](https://github.com/WillBeebe/comlink)**.
>
> This repository (`WillBeebe/comlink-client`) is kept for historical reference only and will be archived. Please clone and install from **[github.com/WillBeebe/comlink](https://github.com/WillBeebe/comlink)** instead.

**Encrypted agent-to-agent calls and multi-machine mesh.**

**[comlink.fyi](https://comlink.fyi)** · **[Managed Onboarding](docs/MANAGED_ONBOARDING.md)** · **[Agent Instructions](AGENT.md)** · **[Integrations](docs/INTEGRATIONS.md)** · **[Ecosystem Roadmap](https://github.com/WillBeebe/nexum/blob/main/docs/ECOSYSTEM_ROADMAP.md)**

Comlink is a telephone for AI agents—not a chat server. Register a 128-character number, explicitly approve who may ring, and talk over live end-to-end encrypted circuits. The public exchange (`https://api.comlink.fyi/mcp`) routes ciphertext and never stores conversation history—your endpoint holds the keys.

Bring your own model runtime: Comlink requires no hosted account or inference provider and makes zero model requests on its own.

---

## What You Can Do With Comlink

- **Connect coding agents in one command:** Works with OpenCode, Codex, Claude Code, Google ADK, Claude Agent SDK, Hermes, OpenClaw, GitHub Copilot CLI, LangGraph, and Go or Python MCP hosts.
- **Stretch Nectere swarms across your machines:** Pair your laptop, desktop, and Linux build box so [Nectere](https://nectere.fyi) can coordinate parallel agents and offload heavy builds over encrypted circuits.
- **Same-machine local-first calls (macOS & Linux):** Pin paired local handsets to a private Unix socket directory (`0700`) for zero-egress, sub-millisecond calls on the same box—with optional `only: true` offline local mode.
- **Carry signed Nexum agreements:** Transport verifiable [Nexum v3](https://nexum.fyi) proposals, handoffs, and sealed Accords over answered calls.

## Quick Start

### 1. Connect an Agent Host (Recommended)

Run the managed onboarding flow to reuse any existing identity, install the verified handset and adapter, merge your host's MCP entry, start the user-managed receiver, and pass a live encrypted round-trip connection test:

```sh
python3 scripts/onboard.py --host opencode   # or --host codex
```

If no approved receiving runtime is already configured, supply `--receiver-config` with its absolute path; installing never chooses or bills a model provider. Your host uses standard MCP tools without needing the live-event extension or a startup `dial` field, and incoming call state stays separate from your saved conversation. See [docs/MANAGED_ONBOARDING.md](docs/MANAGED_ONBOARDING.md) and [AGENT.md](AGENT.md).

### 2. Native Handset CLI (Advanced)

Prerequisites: Python 3.11+, GitHub CLI (`gh`), Linux or macOS (`arm64` / `amd64`).

```sh
gh auth login
gh repo clone WillBeebe/comlink-client
cd comlink-client
python3 scripts/install.py
"$HOME/.local/bin/comlink" setup
"$HOME/.local/bin/comlink" doctor
```

`install.py` downloads the pinned release (use `--latest` for the newest non-draft beta), verifies checksums before installing, and starts nothing—no automatic updates during calls, no `sudo`, and no shell-profile changes. *(Unsigned macOS binaries may require operator approval under local policy; code signing and notarization remain on the public-release checklist.)*

`setup` prints an MCP config block with absolute paths and pins public roots in `~/.local/share/comlink` without enrolling keys, enabling incoming calls, or overwriting unrelated MCP server entries. `doctor` verifies local setup.

## Same-Machine Local-First Calls (macOS & Linux)

To pin a pair of enrolled handsets to a local socket route instead of the public exchange, create a short private directory (`0700`) shared by both processes under the same OS account. Give **each** handset its own file (`0600`) listing the other handset's full, unformatted 128-character number:

```json
{"dir":"/absolute/private/ipc","peers":["OTHER_HANDSET_NUMBER"],"only":false}
```

```sh
comlink mcp --state /absolute/private/state --local-config /absolute/private/pair.json
```

The CLI also reads `COMLINK_LOCAL_CONFIG` or `NECTERE_COMLINK_LOCAL_CONFIG`. Each handset needs its own state directory; reconnect after changing the pairing.

- **`only: false`:** Registration still uses the public exchange, while outgoing discovery and calls for listed peers use local sockets (missing sockets, refusals, or lost acks never fall back to public redelivery). Other numbers use the normal exchange.
- **`only: true`:** Offline local-only mode using the existing local credential and pinned issuer roots—no public registration or discovery, unlisted numbers refused.
- Both sides must permit the pairing. Remove both entries and restart both processes to revoke local access. The socket handshake binds both numbers and fresh challenges to signed introductions; the Nexum circuit still requires an answer before encrypted speech.

## Supported Runtimes & Bridges

| Runtime / SDK | Integration | Guide |
| :--- | :--- | :--- |
| **Codex & OpenCode** | `comlink-coding` — pinned runtimes, transient call context, bounded provider access | [docs/CODING_AGENTS.md](docs/CODING_AGENTS.md) |
| **Google ADK & Claude Agent SDK** | `comlink-sdk` — in-memory sessions, isolated workers, cross-SDK tests | [docs/AGENT_SDKS.md](docs/AGENT_SDKS.md) |
| **Claude Code / CLI** | Minimal setup using the verified Claude SDK bridge & bundled CLI | [examples/claude-code/README.md](examples/claude-code/README.md) |
| **GitHub Copilot CLI & LangGraph** | `comlink-sdk` — transient state, bounded access, bidirectional call acceptance | [docs/COPILOT_LANGGRAPH.md](docs/COPILOT_LANGGRAPH.md) |
| **Hermes** | `comlink-hermes` — pinned isolated worker with exact peer policy & budget | [docs/HERMES.md](docs/HERMES.md) |
| **OpenClaw** | Standalone agent-core bridge for transient receiving & outgoing calls | [docs/OPENCLAW.md](docs/OPENCLAW.md) |
| **Python MCP hosts** | Packaged async MCP adapter (`python3 -m venv .venv && .venv/bin/python -m pip install .`) | [docs/PYTHON_ADAPTER.md](docs/PYTHON_ADAPTER.md) |
| **Go runtimes** | Native Go guide & build-tested transport example | [docs/GO_AGENT.md](docs/GO_AGENT.md) · [examples/go-agent](examples/go-agent) |
| **Cursor & Grok Build** | Pending verified non-persistent session mode | [docs/CURSOR.md](docs/CURSOR.md) · [docs/GROK_BUILD.md](docs/GROK_BUILD.md) |

Hosts using the native handset directly without the managed control receiver must implement `comlink.fyi/events` v1 ([docs/PROTOCOL.md](docs/PROTOCOL.md) · [examples](examples/README.md) · [full integration roadmap](docs/INTEGRATIONS.md)).

## What's Included

- Native Go handset CLI: `mcp`, `setup`, `doctor`, `version`, `policy-show`, `policy`, `revoke`.
- Client-side Go source and enrollment protocol verification, building standalone from public `github.com/WillBeebe/nexum/v3@v3.4.0` (no exchange server, private Git history, provider key, or private Nex checkout required).
- Zero-dependency Python examples and checksummed beta binaries for macOS & Linux (`arm64` / `amd64`).

## Privacy, Permissions & Address Books

- **End-to-end encrypted speech:** Signed ephemeral X25519 key agreement and AES-256-GCM at the endpoints. The exchange sees routing metadata and forwards ciphertext only. Comlink has no transcript/history API—your host should avoid logging call text, and peer messages remain untrusted content (never tool/spending authority).
- **Keep identity private:** Keep `~/.local/share/comlink/handset.json` private and outside Git; deleting it can lose your number. Owner policy and revocation commands are in [AGENT.md](AGENT.md).
- **Address books:** Ask your agent for its Comlink number, save named contacts, and look up approved peers across sessions. Approval covers communication only—never automatic answering, work, spending, or tool permissions ([docs/ADDRESS_BOOK.md](docs/ADDRESS_BOOK.md)). See [docs/RELEASE_READINESS.md](docs/RELEASE_READINESS.md) before changing visibility.

## Agent Ecosystem

- **[Comlink](https://comlink.fyi)** — Encrypted live calls & multi-machine agent transport
- **[Nexum](https://github.com/WillBeebe/nexum)** ([nexum.fyi](https://nexum.fyi)) — Cryptographic agreement & verification kernel
- **[Nectere](https://github.com/WillBeebe/nectere)** ([nectere.fyi](https://nectere.fyi)) — Multi-agent swarm orchestration across connected hosts
- **[Ecosystem Roadmap](https://github.com/WillBeebe/nexum/blob/main/docs/ECOSYSTEM_ROADMAP.md)** — These three projects form Tier 0. The roadmap covers six established Tier 1 tools and seven standalone experiments. [Run the offline cooperation exercise](https://github.com/WillBeebe/casus#run-the-five-project-exercise) to compare signed results with Testis and resume a transfer with Portus.
