<div align="center">

<h1>🐧 Patrolon Agent for Linux</h1>

<h3>Your infrastructure. Always on patrol.</h3>

<p><b>Eyes on every host: outgoing only, read only, your machine stays untouched.</b></p>

<p>
  <a href="https://github.com/patrolon/patrolon-agent-linux/actions/workflows/ci.yml"><img src="https://github.com/patrolon/patrolon-agent-linux/actions/workflows/ci.yml/badge.svg" alt="CI status"></a>
  <img src="https://img.shields.io/badge/license-AGPL_3.0_or_later-3DD6A3?style=for-the-badge" alt="license AGPL 3.0 or later">
  <img src="https://img.shields.io/badge/Go-1.27.5-00ADD8?style=for-the-badge&logo=go&logoColor=white" alt="Go 1.27.5">
  <img src="https://img.shields.io/badge/Docker-ready-2496ED?style=for-the-badge&logo=docker&logoColor=white" alt="Docker">
  <img src="https://img.shields.io/badge/arch-amd64_|_arm64-555555?style=for-the-badge&logo=linux&logoColor=white" alt="arch amd64 | arm64">
</p>

<p>
  <a href="https://patrolon.dev/docs"><img src="https://img.shields.io/badge/📖_Read_the_documentation-patrolon.dev%2Fdocs-3DD6A3?style=for-the-badge&labelColor=0d1117" height="48" alt="Read the documentation at patrolon.dev/docs"></a>
</p>

<p>
  <a href="https://github.com/patrolon/patrolon-core">🧠 Core</a> ·
  <a href="https://github.com/patrolon/patrolon-admin">🖥️ Admin</a> ·
  <b>🐧 Agent</b> ·
  <a href="https://github.com/patrolon/patrolon-dockerproxy">🚧 Docker proxy</a> ·
  <a href="https://github.com/patrolon/patrolon-protocol">📜 Protocol</a>
</p>

</div>

The [Patrolon](https://github.com/patrolon) agent for Linux hosts and Docker.
It reports to Patrolon Core over an outgoing WebSocket, listens on no network
port, runs no commands and cannot change anything on the host.

## ✨ Highlights

| Feature | What you get |
|---|---|
| 📡 **Outgoing only** | A WebSocket to Core; no listening network port |
| 📊 **The whole picture** | CPU, memory, load, disks, network interfaces and containers |
| 🐳 **Container events** | Start, stop, exit codes, out of memory and health changes |
| 🔒 **Read only Docker** | No Docker socket; it asks a [filtering proxy](https://github.com/patrolon/patrolon-dockerproxy) |
| 💾 **Offline buffer** | Events and metrics survive outages and restarts |
| 👥 **Separate users** | Agent and proxy run apart, with no capabilities |

## 🧭 How it works

```mermaid
flowchart LR
    subgraph host["Monitored host"]
        daemon[("Docker daemon")]
        proxy["dockerproxy<br/>user 65532, no network"]
        agent["agent<br/>user 64750"]
        files[/"/proc files and /sys<br/>read only"/]
        data[("agent data volume<br/>key, offline buffer")]
    end
    core["Patrolon Core"]

    proxy -- "GET only, filtered<br/>/var/run/docker.sock" --> daemon
    agent -- "unix socket, group 65532" --> proxy
    agent --> files
    agent <--> data
    agent -- "HTTPS / WebSocket, outgoing" --> core
```

## 📖 Documentation

Setup, configuration and everyday use live on the website.

| Guide | Inside |
|---|---|
| **[Install the agent](https://patrolon.dev/docs/en/install/agent.html)** | Agent and Docker proxy, pairing |
| **[Linux agent](https://patrolon.dev/docs/en/integrations/linux-agent.html)** | What it collects and how to check it |
| **[Environment variables](https://patrolon.dev/docs/en/install/env.html#agent)** | Every setting |

## 🛡️ Security promise

* The agent never touches the Docker socket.
* Environment variables, command lines, logs and unrelated labels are never read.
* Read only root filesystem, no capabilities, memory and process limits in the example setup.
* Plain HTTP to another machine is refused unless you explicitly allow it; the agent signs in with its own Ed25519 key.

The full picture, limits included, is on the **[security page](https://patrolon.dev/docs/en/security.html)**.

<details>
<summary>🔏 <b>Verify the image</b></summary>
<br>

Image: `ghcr.io/patrolon/patrolon-agent-linux`. Release images carry an SBOM and build provenance and are signed with [cosign](https://docs.sigstore.dev/cosign/system_config/installation/) (keyless).

```sh
cosign verify ghcr.io/patrolon/patrolon-agent-linux:0.0.1 \
  --certificate-identity-regexp '^https://github\.com/patrolon/patrolon-agent-linux/\.github/workflows/ci\.yml@refs/(heads/main|tags/v.+)$' \
  --certificate-oidc-issuer https://token.actions.githubusercontent.com
```

</details>

## 🧪 Development

`make dev` starts it. More in the **[development guide](https://patrolon.dev/docs/en/development.html)**.

## 🏷️ Releasing

Merge a pull request. When it changes what is shipped (`feat`, `fix`, `perf`,
`refactor`, `revert` or a dependency update), CI releases the next patch version
of the image and tags it.

## ⚖️ License

[GNU Affero General Public License v3.0 or later](LICENSE).

Copyright (C) 2026 Orkun KARAKUŞ

The "Patrolon" name and logo belong to Orkun KARAKUŞ. Derived products must use a different name and logo.

<div align="center">
<br>
<sub>🛡️ Patrolon by <a href="https://orkunkarakus.com">Orkun KARAKUŞ</a></sub>
</div>

## 👨‍💻 Author

<div align="center">

<a href="https://orkunkarakus.com">
  <img src="docs/images/author.svg" width="100%" alt="Designed and built by Orkun KARAKUŞ">
</a>

<p>
  <a href="https://orkunkarakus.com"><img src="https://img.shields.io/badge/🌍_orkunkarakus.com-3DD6A3?style=for-the-badge" alt="orkunkarakus.com"></a>
</p>

</div>
