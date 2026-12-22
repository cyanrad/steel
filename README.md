# Steel

An agentic coding harness built for long-running projects where quality matters.

![Steel](docs/screenshot.png)

## Highlights

- **Multi-provider agents** — Run Claude, Cursor, and Gemini side by side with seamless context handoffs.
- **Safe parallel threads** — Hard per-file write locks and shared decision history prevent concurrent agents from colliding.
- **Projects & tasks** — Project cards, Kanban tickets, and approval gates built in.
- **Git & GitHub workflow** — Manage branches, worktrees, diffs, PRs, and issues directly inside the app.

## Download

Every push to `main` publishes a [GitHub Release](https://github.com/cyanrad/steel/releases) with:

- `steel.exe` for Windows (x64).
- `steel-macos-universal.zip` for macOS 12+ (Apple Silicon and Intel).

The macOS app is ad-hoc signed but not notarized.
After unzipping, move `Steel.app` to Applications and clear the download quarantine once:

```bash
xattr -dr com.apple.quarantine /Applications/Steel.app
```

Computer Use is currently Windows-only.

## Running

Requires [Go](https://go.dev/), [Node.js](https://nodejs.org/), and [Wails v3](https://v3.wails.io/).
macOS builds also need the Xcode Command Line Tools (`xcode-select --install`).

```bash
# Development mode (hot reload)
wails3 dev

# Production build for the host OS
# Windows: build/release/steel.exe
# macOS:   build/release/Steel.app
wails3 build

# macOS universal (arm64 + amd64) app, zipped to build/release/steel-macos-universal.zip
wails3 task package:darwin
```
