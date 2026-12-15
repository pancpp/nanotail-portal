# AGENTS.md

This file provides guidance to AI coding agents working with code in this repository.

## Overview

Go (Echo v5) backend plus React/Vite WebUI for managing Tailscale on a "nanotail" device (NanoPi Zero2). Device releases and upgrade packages target **Linux/ARM64 only**. `README.md` is the detailed behavioral spec (API contracts, upgrade/recovery semantics, factory reset, config). Behavior-changing commits usually update it, so check the relevant README section before changing behavior. Commit subjects use `feat:`, `fix:`, `refactor:`, `chore:`, and `ui:` prefixes.

## Commands

Backend (no frontend build needed):

```sh
go test -race ./...
go vet ./...
go test -race -run TestName ./app/...      # single test
go run . --data-dir ./data                 # serves on 127.0.0.1:7080; default login admin/admin
```

Always pass `--data-dir` (or set `NANOTAIL_DATA_DIR`) when running locally. The default is the device path `/srv/nanotail-portal/data`. An untagged binary serves the UI from `webui/dist` relative to the working directory, so to see pages, build the WebUI first and run from the repo root.

Embedded-WebUI build tag (`embedwebui`). `app/embedded_webui_test.go` exists only under this tag and needs `webui/dist` built first:

```sh
npm --prefix webui ci && npm --prefix webui run build
go test -race -tags embedwebui ./...
go vet -tags embedwebui ./...
```

Frontend (`webui/`; unit tests need Node 22.6+ for TypeScript type stripping):

```sh
npm --prefix webui run dev                    # Vite; proxies /api to 127.0.0.1:7080
npm --prefix webui test                       # node --test on tests/*.test.mjs (imports src/*.ts directly)
node --experimental-strip-types --test webui/tests/upgrade.test.mjs   # single test file
npm --prefix webui run typecheck
npm --prefix webui run test:routing-browser   # headless Chrome; needs a prior build; CHROME_BIN overrides path
```

`routing.browser.mjs` is the only browser-test entry point. The other `*.browser.mjs` files export `check*` functions that it imports and runs against mocked API responses.

Python utilities (`scripts/`) are host-side tools, not part of the portal binary: release packaging (`release_package.py`) and its key generator (`gen_release_cert.py`, writing `.release-signing/release-{private,public}.pem`), whose Ed25519 release-signing key is unrelated to the per-install JWT key. The systemd unit, the nginx site (HTTPS), and its TLS certificate belong to the device image project (`../nanotail-images`); the portal itself serves only plain HTTP, and `release.sh` packages no integration files. Install and test them with:

```sh
python3 -m pip install -r scripts/requirements.txt
python3 -m unittest discover -s scripts -p 'test_*.py'
python3 scripts/test_release_package.py      # single utility
python3 scripts/test_release_package.py -k test_name   # single test
```

Each utility's Python tests live in `scripts/test_*.py` and run with `unittest`.
Use temporary files and test keys. Python scripts are tested in Python; Go tests
cover Go code.

GraphQL code generation (required after editing `app/graph/schema.graphqls`):

```sh
cd app && go tool gqlgen generate
```

Build/release:
- `./build.sh` builds the WebUI, regenerates GraphQL, and produces a static `embedwebui` binary at `build/releases/<version>/nanotail-portal` (default target linux/arm64; `GOOS`/`GOARCH` override it; `NANOTAIL_BUILD_VERSION` and `NANOTAIL_BUILD_DIR` override the version and output dir). Version metadata is injected into `conf.gVersion` and related vars via `-ldflags -X`.
- `./run.sh [args]` builds for the host and runs with `--data-dir ./data`.
- `./release.sh --key .release-signing/release-private.pem [--public-key PATH]` builds, then signs and verifies (against `release-public.pem` next to the private key by default; `release_package.py verify` always needs `--public-key`) an upgrade package with `scripts/release_package.py` (Python 3 and the `cryptography` package), writing `build/nanotail-portal-<version>-linux-arm64.tar.gz`. Devices trust only `/etc/ssl/nanotail/release-public.pem` (`upgrade.TRUSTED_KEYS_PATH`, installed by the image; no key is embedded). Only a clean tree at an exact semver tag gets the tag as its version. Anything else becomes `v0.0.0-dev.<commit-count>.<UTC timestamp>+g<hash>[.dirty]`. The script refuses to overwrite an existing archive.

## Architecture

**Startup sequence (`main.go`)**: `--upgrade-recover` mode runs `upgrade.RunRecovery` and nothing else → prepare data dir → `conf.Init` → `logger.Init` → `upgrade.Init` (trusted keys from `/etc/ssl/nanotail/release-public.pem`, where a missing or unsafe file only disables package verification; startup recovery of an interrupted install; staged package) → `database.Init` → `migrations.Init` (auto-applied, flock-guarded) → `app.Init` (auth key, `tailscale.Init`, then the HTTP server and background workers) → `factoryreset.Init` (RECOVERY-button monitor; it runs after `app.Init` because a reset logs out through package `tailscale`). `upgrade.MarkReady` then confirms a newly upgraded release. If that fails, the portal exits and recovery restores the previous release. `main` then waits for a server error, a signal, or `upgrade.Requested()`, and drains the portal with `app.Shutdown` (`app.Errors()` reports an unexpected server stop). For an upgrade it calls `upgrade.Install(database.Close)` and exits so systemd restarts the new release; otherwise it calls `upgrade.Abort()`. Upgrade procedures live in package `upgrade` (`upgrade/upgrade.go` holds the package-level lifecycle); `main` only calls them in order.

**Maintenance gate**: `upgrade.Gate` is a single-owner lock held while an upgrade install is pending (`upgrade.Service.Busy`). Meanwhile, `app.maintenanceMiddleware` returns 503 for everything except `POST /api/v1/query`. The GraphQL layer itself restricts that endpoint to `upgradeStatus`-only operations (`app/upgrade_graphql.go`).

**Global singletons**: `conf` (viper; flags are parsed in `init()`), `database.DB()` (bun + SQLite), `auth` (JWT signing key in `<data-dir>/nanotail-portal.key`), and `logger` are package-level globals initialized in order. Config comes only from YAML. Env vars do not override settings, except `NANOTAIL_DATA_DIR` for the data directory. Paths for config, DB, and logs resolve relative to the data dir (`conf/paths.go`).

**HTTP surface (`app/app.go`)**: two routes only. `POST /api/login` is public. `POST /api/v1/query` is the JWT-protected GraphQL endpoint and carries every feature. Add features to GraphQL, not as new REST routes. `webui.Init` serves the SPA either from embedded `dist` (`embedwebui` tag) or from `webui/dist` on disk (untagged).

**GraphQL (`app/graph/`)**: gqlgen with one schema file (`schema.graphqls`), a single-file `generated.go`, and follow-schema resolvers (`preserve_resolver: true`). Only `schema.resolvers.go` is gqlgen-managed. Its methods are one-line delegates to lowercase methods in hand-written files (`upgrade.go`, `routing.go`, `tailscale.go`, …, and `user.resolvers.go` despite its name). Put logic and `requireAdmin` checks there, not in `schema.resolvers.go`. Resolvers call package `tailscale` functions directly. For everything else, `resolver.go` defines small interfaces (`DeviceStatusReader`, `NetworkHistoryReader`, etc.) that `graph.Resolver` depends on. `app/graph.go` wires concrete implementations (`device.*`, `traffic.Store`, `upgrade.Service`), and tests substitute fakes. Tailscale resolver tests instead install a fake CLI with `tailscale.Init(tailscale.Options{Runner: ...})`. Upgrade types are bound to `upgrade.*` structs in `app/gqlgen.yml`. Mutations gate on `requireAdmin(ctx, Err...)`. Resolver errors are mapped to safe messages and `extensions.code` by the error presenter.

**Domain packages**:
- `tailscale/`: package-level functions (no client instance) that wrap the `tailscale` CLI (no shell) through an injectable `Runner` interface. `tailscale.Init(Options)` reads the `tailscale_*` settings and resets all package state; functions whose names would clash with a type take a `Get` prefix (`GetStatus`, `GetRouting`, …). Mutations are serialized through a 1-slot channel. `Options.LoadOAuth` enables OAuth route approval and peer-relay policy (HuJSON), which share one Tailscale API client (`api.go`) caching one token per scope. It also handles node-key renewal and client updates, which run `tailscale update` in a transient systemd unit (`client_update.go`). `MaintainRouting` runs as a background worker.
- `device/`: Linux host reads and writes: status, hostname, LAN IPv4 via `nmcli`, routing/forwarding, and traffic counters.
- `traffic/`: minute-based recorder that persists 24h history and totals to SQLite. `activityled/` drives the VPN activity LED via sysfs.
- `upgrade/`: GitHub release check → download → signed-package verify (Ed25519 manifest) → staged install → symlink swap (`current`/`previous`) → independent recovery service with a durable journal. `upgrade.Default()` is the `Service` the GraphQL resolvers use; `upgrade.PublicError` maps its errors to safe messages and `UPGRADE_*` codes, and it validates versions and digests itself, so resolvers stay thin. Fixed paths live under `/srv/nanotail-portal` (`upgrade/paths.go`). The package format (`manifest.json` + `manifest.sig`, `format_version: 1`, fixed file layout) is implemented twice. `scripts/release_package.py` creates and verifies release packages. Go `upgrade/package.go` verifies them on the device, and `upgrade/package_create.go` builds packages only for Go tests. Change both sides and their tests together.
- `factoryreset/`: self-contained. Polls the NanoPi Zero2 RECOVERY button (SARADC channel 1 voltage via IIO sysfs); LED1 blinks during the hold (`activityled.TakeOver`, which mutes the traffic monitor until released); a 10-second hold lights it solid for 5 seconds, logs out of Tailscale, points `current` at the `factory` release symlink (auto-created from `current`), deletes other releases, clears `upgrade/` state and `data/`, then `os.Exit`s for systemd to restart. It takes the upgrade `.installation.lock` and skips while an upgrade is pending. `upgrade.pruneReleases` keeps the `factory` target. Active only when running from `/srv/nanotail-portal/releases/<release>/`.
- `migrations/`: bun migrations registered in `init()`. Filenames are `YYYYMMDDHHMMSS_name.go`, and the migration name derives from the filename. Code rollback never rolls back the DB, so migrations must stay compatible with the previous release.

**Testing conventions**: tests never touch host Tailscale, LEDs, or the network. They use fake `tailscale.Runner`s, fake sysfs dirs, temp data dirs, and in-memory/local HTTP transports.

**Frontend (`webui/src/`)**: React 19 + react-router with lazy-loaded pages (`pages/`) and hash routes (`/#/login`), so page refreshes work with the Go static file server. Any action that can be disabled uses `components/Button.tsx` with a translated `disabledReason`, which is shown as a tooltip and to screen readers. An empty reason enables the button. No GraphQL client library: feature modules (`upgrade.ts`, `routing.ts`, `api.ts`, …) build GraphQL requests with `fetch` and must check `errors` even on HTTP 200. Hooks (`use*.ts`) hold polling and flow state. Unit tests import these `.ts` modules directly.

**i18n**: English strings are the catalog keys; `t('English text')` is translated through `src/locales/zh-CN.ts`. `tests/localization.test.mjs` parses the source and fails if any static `t(...)` string lacks a zh-CN entry or a translation drops a placeholder. Every new UI string therefore needs a matching zh-CN entry.
