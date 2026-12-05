<p align="center">
  <img src="docs/icon.webp" alt="Motebot, a small knitted blue robot floating" width="160" height="160">
</p>

<h1 align="center">Motebot</h1>

<p align="center">
  <a href="https://github.com/ahmadarif-lab/motebot/actions/workflows/ci.yml"><img src="https://github.com/ahmadarif-lab/motebot/actions/workflows/ci.yml/badge.svg?branch=main" alt="CI status"></a>
  <a href="https://github.com/ahmadarif-lab/motebot/releases/latest"><img src="https://img.shields.io/github/v/release/ahmadarif-lab/motebot" alt="Latest release"></a>
  <a href="https://github.com/ahmadarif-lab/motebot/releases"><img src="https://img.shields.io/github/downloads/ahmadarif-lab/motebot/total" alt="Downloads"></a>
  <a href="go.mod"><img src="https://img.shields.io/github/go-mod/go-version/ahmadarif-lab/motebot" alt="Go version"></a>
  <img src="https://img.shields.io/badge/dependencies-none-brightgreen" alt="No third-party dependencies">
  <img src="https://img.shields.io/badge/platform-linux%20%7C%20macOS-lightgrey" alt="Linux and macOS">
  <a href="LICENSE"><img src="https://img.shields.io/github/license/ahmadarif-lab/motebot" alt="MIT license"></a>
</p>

**A very small AI assistant for Telegram.** One static Go binary of about 7 MB, no third-party
dependencies, about 12 MB of memory per idle bot (measured on linux/amd64; MCP servers add their own
while in use), and rules that keep it safe even when the model is talked into something.

- Chat, web search (Brave Search) and image generation
- Reads the photos and files you send: PDF, Word, Excel, PowerPoint and text
- Providers: ChatGPT (Codex sign-in), DeepSeek, Z.ai, or any Chat Completions compatible API
- Public bots and private, personal bots from the same program
- Any MCP server: its owner decides which tools are private and which are open to everyone
- MCP servers are started only when needed and stopped when idle
- Approval buttons for tool calls, per-tool allow / ask / deny
- Guided onboarding and one-command installation as a systemd service

## Contents

- [Quick start](#quick-start)
- [Safety model](#safety-model)
- [Providers](#providers)
- [Commands](#commands)
- [Chat commands](#chat-commands)
- [MCP servers](#mcp-servers)
- [Configuration](#configuration)
- [Development](#development)

## Quick start

Requirements: a Linux server with systemd, a bot token from [@BotFather](https://t.me/BotFather), and
either a ChatGPT account or an API key. Web search needs a
[Brave Search API](https://brave.com/search/api/) key; MCP packages need Node.js.

Install the latest release (Linux or macOS, amd64 or arm64), then set up a bot:

```bash
curl -fsSL https://raw.githubusercontent.com/ahmadarif-lab/motebot/main/install.sh | bash
sudo motebot onboard personal            # asks a few questions, installs and starts the service
```

The [script](install.sh) downloads the archive for your machine, checks it against the release's
checksums and puts one file in `/usr/local/bin`. To read it first, download it and run `bash install.sh`.
`MOTEBOT_VERSION` picks a certain version and `MOTEBOT_INSTALL_DIR` another folder.

To upgrade, run it again, then `sudo motebot service install personal && sudo motebot service restart personal`.

Archives and checksums are also on the [releases page](https://github.com/ahmadarif-lab/motebot/releases).
Or build it yourself with Go:

```bash
git clone https://github.com/ahmadarif-lab/motebot && cd motebot
make build-linux                         # static linux/amd64 binary in bin/
sudo ./bin/motebot onboard personal
```

Run `onboard` again at any time to change a setting: Enter keeps the current value.

To try it without installing a service:

```bash
make build
./bin/motebot -dir ./local onboard personal
./bin/motebot -dir ./local run personal
```

## Safety model

The rules are enforced in code, not left to the model.

| Rule | How |
|---|---|
| A private bot answers only its owners | Others get one short notice per hour |
| MCP tools and private notes exist in an owner's direct messages | Everyone else, and every group, only gets tools an owner opened explicitly |
| Only an owner can install servers or open tools | By typing a command or on the server; the model cannot |
| A tool open to others never asks, and a tool that asks is never open | A stranger could only approve their own request |
| Every MCP tool is *allow*, *deny* or, by default, *ask* | Asking shows the exact arguments with Allow and Deny buttons; no answer means no |
| The model cannot reach the file system | Replies are plain text, images are uploaded from memory, and there is no file or shell tool |
| MCP servers never see the bot's keys | They get a basic environment and only the variables listed for them |
| Strangers are rate limited | Messages, images and tool calls, per user and in total |

As a service, each bot runs as its own user, sandboxed by systemd (`ProtectHome`,
`ProtectSystem=strict`, no capabilities, a memory limit). The secrets file is readable by root only and
passed to the process by systemd.

**An installed MCP server runs with the access of its bot**, including that bot's other keys. Install
only packages you trust, and never on a bot that holds more than that server should see.

## Providers

| `provider` | Sign-in | Default model | Images |
|---|---|---|---|
| `codex` | ChatGPT account (`motebot login`) | `gpt-5.6-luna` | yes |
| `deepseek` | `DEEPSEEK_API_KEY` | `deepseek-flash` | with a ChatGPT sign-in |
| `zai` | `ZAI_API_KEY` | `glm-5.4` | with a ChatGPT sign-in |
| `openai` | `OPENAI_API_KEY` and `base_url` | set your own | with a ChatGPT sign-in |

For the Z.ai coding plan, set the API base URL to `https://api.z.ai/api/coding/paas/v4`. Image
generation always uses the ChatGPT sign-in, whatever the chat provider is, and needs a ChatGPT plan that
includes it.

The ChatGPT sign-in uses the same OAuth flow as the Codex command line tool; use it with your own
account and within OpenAI's terms. On a remote server, forward the callback port while signing in:

```bash
ssh -L 1455:127.0.0.1:1455 you@server
sudo motebot login personal
```

## Commands

| Command | |
|---|---|
| `motebot onboard <bot>` | Create or change a bot, optionally installing it as a service |
| `motebot run <bot>` | Run in the foreground |
| `motebot login <bot>` | Sign in with ChatGPT |
| `motebot service install\|start\|stop\|restart\|status\|logs\|uninstall <bot>` | Manage the systemd instance `motebot@<bot>` |
| `motebot mcp <bot> <action>` | Manage MCP servers |

Settings live in `/etc/motebot` (`-dir` or `MOTEBOT_DIR` to change it): `<bot>.json`, `<bot>.env`
(secrets) and the prompt files.

## Chat commands

`/help` and `/reset`. In groups the bot answers only when mentioned or replied to; messages that are not
addressed to it are neither answered nor remembered.

## Photos and files

Send a photo or a file, with or without a caption, or reply to one with a question. Albums are read
together. In groups the caption or the reply has to address the bot.

| Kind | How it is read |
|---|---|
| JPEG, PNG, WebP, GIF | By the model, which has to accept images |
| PDF | By the model, which has to accept PDF files |
| Word, Excel, PowerPoint (`.docx`, `.xlsx`, `.pptx`) | Motebot takes the text out; any model |
| Text files (code, CSV, JSON, logs, …) | As text; any model |

One message takes up to 20 MB of files (the Bot API's limit) and about 60,000 characters of document
text. Files stay in memory, are never written to disk, and are forgotten with the conversation or
earlier when memory is needed. Voice, audio and video are not read.

## MCP servers

Every bot can use [Model Context Protocol](https://modelcontextprotocol.io) servers over stdio. Each bot
has its own list, settings, keys and limits. A server's tools are loaded into a conversation only when
the model asks for that server, which keeps requests small, and its process stops after
`mcp_idle_minutes` without use.

On the server:

```bash
sudo motebot mcp personal add @modelcontextprotocol/server-memory
sudo motebot mcp personal env memory SOME_API_KEY      # value read from standard input
sudo motebot mcp personal tools memory
sudo motebot mcp personal allow memory read_graph      # run without asking
sudo motebot mcp personal public memory read_graph     # open to everyone
sudo motebot mcp personal private memory               # owners only again
```

With `mcp_chat_commands` on, an owner can do the same from a direct message with `/mcp`. These commands
are handled by the program; the model cannot call them, and API keys are never sent through Telegram.

### Private and public tools

| | Owner, direct message | Anyone else, and groups |
|---|---|---|
| Newly installed server | every tool, asking first | nothing |
| Tool set to `allow` | runs | nothing |
| Tool made `public` | runs | runs, within the hourly limits |
| Tool set to `deny` | blocked | blocked |

**A public tool can be run by anyone who can talk to the bot, with your keys and in your name.** Open
only tools that are harmless in a stranger's hands, never ones that read personal data or change
something.

Packages come only from the npm registry, are pinned to the version you confirmed and are installed with
`--ignore-scripts`. Servers that are not npm packages can be listed under `mcp_servers` in the
configuration file (`public_tools` opens tools there); tools denied there cannot be opened by a command.

## Configuration

One JSON file per bot. Unknown settings are rejected, so a typo cannot silently weaken a rule. See
[`examples/public.json`](examples/public.json) and [`examples/personal.json`](examples/personal.json).

| Setting | Meaning |
|---|---|
| `public` | Answer anyone; requires message limits |
| `allowed_users` | Owners' Telegram user ids. Required for a private bot, optional for a public one |
| `provider`, `model`, `base_url`, `reasoning_effort` | Which model answers |
| `prompt_files` | Instructions used in every chat |
| `private_prompt_files` | Added only in an owner's direct messages |
| `search`, `images` | Switch the built-in abilities |
| `limits` | `messages_per_user_hour`, `messages_per_hour`, `images_per_user_hour`, `images_per_hour`, `tool_calls_per_user_hour`, `tool_calls_per_hour`, `tool_rounds` |
| `mcp_servers`, `mcp_chat_commands`, `mcp_idle_minutes`, `node_dir` | MCP |
| `timezone` | Time zone told to the model |

## Development

```bash
make test        # go vet and the tests, with the race detector
make dist        # release archives and checksums in dist/
```

Pushing a tag such as `v1.2.3` runs the tests and publishes a release with those archives.

```
.
├── main.go              Command line
├── internal/
│   ├── bot/             Who is answered with which abilities, tool loop, approvals, limits
│   ├── chat/            Chat Completions providers
│   ├── codex/           ChatGPT sign-in, replies and images
│   ├── config/          Settings and the checks that refuse unsafe ones
│   ├── console/         Onboarding, service and MCP commands
│   ├── llm/             Provider-neutral conversation types
│   ├── mcp/             MCP servers: processes, registry, installation
│   ├── search/          Brave Search
│   └── telegram/        The part of the Bot API in use
├── deploy/              systemd unit, embedded in the binary
├── install.sh           Installer for released binaries
├── examples/            Example configurations
└── tests/               Tests through the public API
```

## License

[MIT](LICENSE)
