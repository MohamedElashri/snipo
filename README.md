# Snipo

[![Leave a tip on Ko-fi](https://img.shields.io/badge/Ko--fi-Leave%20a%20tip-913F51?style=for-the-badge&logo=ko-fi&logoColor=white)](https://ko-fi.com/melashri)

<p align="center">
  <strong>A lightweight, self-hosted snippet manager for single users.</strong><br>
  <em>Secure your code snippets, organize them seamlessly, and access them from anywhere.</em>
</p>

<p align="center">
  <a href="https://github.com/MohamedElashri/snipo/actions/workflows/snipo-ci.yml"><img src="https://github.com/MohamedElashri/snipo/actions/workflows/snipo-ci.yml/badge.svg" alt="Snipo CI"></a>
  <a href="https://github.com/MohamedElashri/snipo/actions/workflows/snippy-ci.yml"><img src="https://github.com/MohamedElashri/snipo/actions/workflows/snippy-ci.yml/badge.svg" alt="Snippy CI"></a>
  <a href="https://github.com/MohamedElashri/snipo/actions/workflows/vscode-ci.yml"><img src="https://github.com/MohamedElashri/snipo/actions/workflows/vscode-ci.yml/badge.svg" alt="VS Code CI"></a>
  <a href="https://github.com/MohamedElashri/snipo/actions/workflows/extension-ci.yml"><img src="https://github.com/MohamedElashri/snipo/actions/workflows/extension-ci.yml/badge.svg" alt="Extension CI"></a>
  <a href="https://github.com/MohamedElashri/snipo/actions/workflows/unified-release.yml"><img src="https://github.com/MohamedElashri/snipo/actions/workflows/unified-release.yml/badge.svg" alt="Unified Release"></a>
  <a href="LICENSE"><img src="https://img.shields.io/badge/License-AGPLv3-blue.svg" alt="License: AGPL v3"></a>
</p>

<p align="center">
  <a href="docs/screenshots/dashboard.png"><img src="docs/screenshots/dashboard.png" width="1000" alt="Snipo dashboard showing nine snippets in the Service Toolkit folder, with favorites, tags, and language labels"></a>
</p>

---

## What is Snipo?

**Snipo** is a self-hosted snippet management ecosystem built for developers who want complete control over their data. It is designed specifically for a single user, avoiding the complexity of tenant isolation and user accounts in favor of simplicity and strong security.

Whether you're in the terminal, IDE, or browser, Snipo ensures your code fragments, commands, and notes are always at your fingertips.

> **Note**: Snipo is designed for a single user. One master password protects the entire instance. No user management overhead!

## Quick Start

Getting started with Snipo via Docker is incredibly easy.

1. **Clone the repository**:
   ```bash
   git clone https://github.com/MohamedElashri/snipo.git
   cd snipo
   ```

2. **Configure your environment**:
   Create a `.env` file from the provided example and fill in the necessary placeholders (like your master password).
   ```bash
   cp .env.example .env
   chmod 600 .env
   ```

3. **Start the instance**:
   ```bash
   docker compose up -d
   ```

Snipo will now be running on `http://localhost:8080`. 

> **Important**: Before exposing Snipo to the internet, please read the [Deployment Guide](docs/deployment.md) for production recommendations!

## Build from source

Install Meson 1.3+, Ninja, and the Go version in `go.mod`.

```sh
meson setup build-meson
meson compile -C build-meson
meson test -C build-meson --print-errorlogs
```

The server is `build-meson/snipo`. Build the terminal client separately with
`meson compile -C build-meson snippy`. Use `-Dbuildtype=debug` to keep Go debug
symbols or `-Drace=true` to enable the server race tests. For browser and VS Code
extensions, install Node.js and run the `setup-extensions` target first, then
`browser-extensions` or `vscode-extension`. The extension targets use the
existing npm and packaging scripts.

## The Snipo Ecosystem

Snipo extends far beyond a web interface. Check out the dedicated clients:

| Client | Description | Link |
|--------|-------------|------|
| **Snippy** | Fast TUI (Terminal User Interface) client | [View TUI](tui/README.md) |
| **VS Code** | Editor extension for seamless workflow | [View Extension](vscode-extension/README.md) |
| **Browser** | Chrome & Firefox companion extension | [View Browser Ext](extension/README.md) |

## Screenshots

All four screenshots show the freshly created **Service Toolkit** collection in v2.2.3. Click a screenshot to open it full size.

| Dashboard | Multi-file editing |
| :---: | :---: |
| <a href="docs/screenshots/dashboard.png"><img src="docs/screenshots/dashboard.png" width="420" alt="Snipo dashboard showing nine snippets with favorites, tags, and language labels"></a> | <a href="docs/screenshots/multi-file-editor.png"><img src="docs/screenshots/multi-file-editor.png" width="420" alt="Snipo editing the HTTP health probe in CodeMirror 6, with probe.py, tests.py, and README.md open as tabs"></a> |

| Snippy terminal client | VS Code integration |
| :---: | :---: |
| <a href="docs/screenshots/snippy.png"><img src="docs/screenshots/snippy.png" width="420" alt="Snippy showing the HTTP health probe’s tests.py file with syntax highlighting and keyboard shortcuts"></a> | <a href="docs/screenshots/vscode.png"><img src="docs/screenshots/vscode.png" width="420" alt="VS Code with the Snipo sidebar expanded to Service Toolkit and the JSON log formatter open in the editor"></a> |

## Documentation

Dive deeper into configuring, securing, and developing Snipo:

- ⚙️ [Deployment & Configuration](docs/deployment.md)
- 🛡️ [Security Model & Controls](SECURITY.md)
- 💡 [Feature Guide](docs/features.md)
- 🖌️ [CSS Customization](docs/customization.md)
- 🛠️ [Development & Contribution Guide](docs/Development.md)
- 📜 [OpenAPI Specification](docs/openapi.yaml)
- 📝 [Changelog](docs/CHANGELOG.md)

## Support

Tips are optional and help maintain the project.

**[Leave a tip on Ko-fi](https://ko-fi.com/melashri)**

## ⚖️ License

Snipo is open-source software licensed under the [GNU Affero General Public License v3.0](LICENSE).
