<!-- markdownlint-configure-file {
  "MD013": { "tables": false, "code_blocks": false },
  "MD033": {
    "allowed_elements": [
      "a",
      "br",
      "details",
      "em",
      "h1",
      "img",
      "p",
      "picture",
      "source",
      "strong",
      "summary"
    ]
  },
  "MD041": false
} -->

<p align="center">
  <img src="assets/branding/astrlink-logo.png" alt="AstrLink" width="84" />
</p>

<h1 align="center">AstrLink</h1>

<p align="center">
  <strong>English</strong> ·
  <a href="README.zh-CN.md">简体中文</a> ·
  <a href="README.ja.md">日本語</a>
</p>

<p align="center">
  <a href="https://github.com/Calcium-Ion/AstrLink/releases"><img
    src="https://img.shields.io/github/v/release/Calcium-Ion/AstrLink?label=Release&color=0969da"
    alt="GitHub Release"
  /></a>
  <a href="https://hub.docker.com/r/calciumion/astrlink"><img
    src="https://img.shields.io/docker/v/calciumion/astrlink?sort=semver&label=Docker&color=2496ed"
    alt="Docker Image"
  /></a>
  <a href="LICENSING.md"><img
    src="https://img.shields.io/badge/License-Apache--2.0%20%2F%20AGPL--3.0-2da44e"
    alt="License: Apache-2.0 / AGPL-3.0"
  /></a>
  <a href="https://awesomensgo.dev/apps/astrlink"><img
    src="https://awesomensgo.dev/badge.svg"
    alt="Listed on Awesome NSGo"
    height="20"
  /></a>
</p>

<p align="center">
  <strong>A local privacy gateway for AI agents.</strong><br />
  AstrLink detects and redacts sensitive content on your device before requests
  reach any provider, and restores placeholders locally in responses. It also
  manages subscriptions, APIs, routing, client setup, and agent delegation.
</p>

<p align="center">
  <a href="#installation">Installation</a> ·
  <a href="#getting-started">Getting started</a> ·
  <a href="#features">Features</a> ·
  <a href="#docker-server">Docker server</a> ·
  <a href="#documentation">Documentation</a>
</p>

<picture>
  <source
    media="(prefers-color-scheme: dark)"
    srcset="assets/screenshots/requests-dark.en.jpg"
  />
  <source
    media="(prefers-color-scheme: light)"
    srcset="assets/screenshots/requests-light.en.jpg"
  />
  <img
    alt="AstrLink live request monitoring with simulated data"
    src="assets/screenshots/requests-light.en.jpg"
  />
</picture>

<p align="center">
  <em>
    Live requests with simulated accounts, usage, and messages. The preview
    switches automatically with your GitHub theme.
  </em>
</p>

## Features

### On-device privacy and private input

- Before a request goes upstream, AstrLink checks for secrets, email addresses,
  phone numbers, and other sensitive text using built-in rules, custom regex
  rules, or a local privacy model (AstrLink Guard, with Core ML GPU support on
  Apple Silicon and DirectML on Windows), then warns, blocks, or replaces
  matches with placeholders.
- Response restoration converts placeholders returned by the model back to their
  original values on your device so agents can continue running tools.
- With Private input and local credential approval, you enter passwords and keys
  in a local AstrLink window after checking the recipient, and AstrLink injects
  them directly into commands (SSH, sudo), forms, or API calls outside the model
  conversation.
- Request body capture is off by default. Stored raw records can be locked with
  the screen and unlocked with Touch ID on macOS.

### Subscriptions and APIs in one place

- Connect Codex, Claude, and Grok subscriptions (including multi-account package
  management), plus OpenAI, Anthropic, Gemini, Google Vertex AI, DeepSeek, Qwen,
  Kimi, GLM, MiniMax, Doubao, xAI, Coding Plans, and compatible gateways such as
  New API.
- Configure multi-key pools for HTTP API providers, or import existing provider
  configs from local agents on first launch.

### Multi-protocol gateway and routing

- Expose OpenAI Responses (including WebSocket), Chat Completions, Anthropic
  Messages, and Gemini endpoints, with protocol conversion matched to upstream
  capabilities.
- Route requests with `astrlink/auto` local classification, model redirects,
  provider priority and failover, session stickiness, and dedicated external
  search and image services (such as Exa and Keenable).

### Agent workflows and plugins

- Write configuration for over 20 clients with one click (including Claude Code,
  Claude Desktop, Codex, Gemini CLI, OpenCode, Pi, DimAgent, and Paseo) and
  install diagnostic MCP and skills.
- Delegate tasks by role to local or remote agents through ACP Link (`acpl`) and
  MCP, with support for parallel role groups.
- Run plugins compatible with New API's plugin format alongside AstrLink
  extensions, installed from the plugin marketplace or a local folder.

### Observability and deployment modes

- Inspect live concurrent sessions, subagent branches, tool call steps, retry
  causes, token usage, and estimated costs.
- Use **My Devices** to sync settings and update devices remotely with AstrLink
  Connect. You can also self-host
  [astrlink-relay](https://github.com/Calcium-Ion/astrlink-relay).
- Run the desktop app on macOS, Windows, and Linux (with tray panel, macOS quota
  widget, and desktop pets), or deploy the multi-arch Docker server image with
  an embedded web console.

## Installation

Download desktop installers from
[GitHub Releases](https://github.com/Calcium-Ion/AstrLink/releases):

| Platform | Packages and requirements                                               |
| -------- | ----------------------------------------------------------------------- |
| macOS    | Apple Silicon / Intel `.dmg` (macOS 13.4 or later, signed & notarized)  |
| Windows  | x64 `.exe` installer                                                    |
| Linux    | x64 `.deb` (Debian 12 or compatible), `AppImage`, and `.tar.gz` archive |

Or install the latest stable release from the command line (verifies SHA-256
automatically):

```sh
# macOS / Linux (x64)
curl -fsSL https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.sh | sh
```

```powershell
# Windows (x64 PowerShell)
irm https://github.com/Calcium-Ion/AstrLink/releases/latest/download/install.ps1 | iex
```

### Docker server

For headless servers or LAN sharing, run the multi-arch image
`calciumion/astrlink:latest` (`linux/amd64`, `linux/arm64`). Port `8317` serves
both the inference API and the web console:

```sh
docker compose up -d
```

Open `http://127.0.0.1:8317` to set the console password and manage the gateway.
For remote ACP workers, see [docker-compose.acp.yml](docker-compose.acp.yml).

> Local privacy and routing classifier weights are not bundled in installers or
> Docker images. Download or import them in the app when needed. To run from
> source, see [CONTRIBUTING.md](CONTRIBUTING.md).

## Getting started

1. **Add providers**: On first launch, import existing local agent configs, or
   open **Providers** to add subscriptions or APIs and fetch the models you
   want. Providers with an empty model list do not handle inference requests.
2. **Connect your agent**: Open **Tokens** or **Agent tools** to configure
   supported clients with one click. For other clients, enter the local gateway
   details manually using the port shown in the app.
3. **Configure safety and routing**: Open **Safety** to enable rules or a local
   privacy model and test them with a dry run. Adjust routing in **Routing**,
   then send a request and verify the provider and model in **Requests**.

<details>
<summary>Manual client setup and endpoint paths</summary>

The default local address is `http://127.0.0.1:8317` (AstrLink picks another
port if `8317` is in use). Example settings for an OpenAI-compatible client:

- **Base URL**: `http://127.0.0.1:8317/v1`
- **API Key**: An access token created in **Tokens**
- **Model**: A model ID from the provider's model list, or an enabled redirect
  rule name

| API protocol            | Request path                             |
| ----------------------- | ---------------------------------------- |
| OpenAI Responses        | `/v1/responses`                          |
| OpenAI Chat Completions | `/v1/chat/completions`                   |
| Anthropic Messages      | `/v1/messages`                           |
| Gemini                  | `/v1beta/models/{model}:generateContent` |

</details>

## More screenshots

Click any image to view it at full size. All figures and conversations below use
simulated data. Also see the
[compact window view](assets/screenshots/requests-compact.en.jpg).

| Overview                                                                                                                             | Providers                                                                                                                                                       |
| ------------------------------------------------------------------------------------------------------------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------- |
| [![Overview with simulated usage](assets/screenshots/overview.en.jpg)](assets/screenshots/overview.en.jpg)                           | [![Providers with simulated accounts, quotas, costs, and performance](assets/screenshots/providers.en.jpg)](assets/screenshots/providers.en.jpg)                |
| **On-device privacy protection**                                                                                                     | **Request details**                                                                                                                                             |
| [![Local privacy detection and response restoration settings](assets/screenshots/privacy.en.jpg)](assets/screenshots/privacy.en.jpg) | [![Agent conversation with expanded tool calls and performance statistics](assets/screenshots/request-detail.en.jpg)](assets/screenshots/request-detail.en.jpg) |

## Documentation

| Document                                                                            | Contents                                                                                     |
| ----------------------------------------------------------------------------------- | -------------------------------------------------------------------------------------------- |
| [User guides (Chinese)](docs/guides/README.md)                                      | Pay-as-you-go & Coding Plan setup, model tests, Responses WebSocket, stickiness, and billing |
| [Desktop settings (Chinese)](apps/desktop/README.md)                                | Gateway port, system proxy, tray panel, local privacy model installation, and diagnostics    |
| [Self-hosted relay (astrlink-relay)](https://github.com/Calcium-Ion/astrlink-relay) | Open-source encrypted relay for AstrLink Connect (Docker Compose & systemd)                  |
| [Plugin API (Chinese)](docs/plugins/plugin-api.md)                                  | Writing and publishing New API-compatible plugins and AstrLink extensions                    |
| [Core guide (Chinese)](core/README.md)                                              | Running `astrlink-core` and `astrlink-mcp` standalone with CLI flags                         |
| [convo module](convo/README.md)                                                     | Dependency-free Go library for session and user-turn tracking on stateless LLM API traffic   |
| [Contributing (Chinese)](CONTRIBUTING.md)                                           | Development environment, running from source, test suites, and platform packaging            |

## FAQ

<details>
<summary>Show frequently asked questions</summary>

- **Why does my client report an authentication error?** Make sure you use a
  valid AstrLink access token. If **Requests** shows an upstream 401 or 403,
  check the provider's API key or subscription login status.
- **Why is a model missing, or why are no providers available?** Check that the
  provider is enabled, its model list includes the requested model, and its
  inbound protocols match the request. When using model redirects, verify that
  the rule is enabled and a provider supports the target model.
- **Why are requests rejected after enabling a privacy model?** Check that the
  model finished downloading or importing, and inspect the error in
  **Requests**. When the model is unavailable, AstrLink rejects requests until
  the model recovers.
- **Will clients still work after I close the window?** Hiding to the tray keeps
  the gateway running; quitting the app stops it. See
  [Desktop settings (Chinese)](apps/desktop/README.md).

</details>

## Feedback and license

Report issues through
[GitHub Issues](https://github.com/Calcium-Ion/AstrLink/issues) with your OS,
app version, reproduction steps, and redacted error details. Keep API keys,
access tokens, and private request bodies out of reports.

AstrLink's own source code is licensed under [Apache-2.0](LICENSE). Third-party
components retain their respective licenses and attributions. Core links
[RelayKit](https://github.com/QuantumNous/new-api/tree/main/relaykit)
(AGPL-3.0); distributing builds that include it or offering the corresponding
functionality over a network requires compliance with the combined license
terms. See [LICENSING.md](LICENSING.md) for details.
