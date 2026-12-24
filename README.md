# LazyGCP

A fast, keyboard-driven terminal UI for Google Cloud Platform built with Go and [Charmbracelet](https://charm.sh/) (`bubbletea/v2`, `bubbles/v2`, `lipgloss/v2`).

LazyGCP talks directly to GCP REST APIs for instant browsing, filtering, YAML inspection, and log tailing—reserving the `gcloud` CLI only for interactive handoffs (IAP SSH, kubeconfig credentials) and copyable command previews.

## Features (v0.1)

- **Zero-config `gcloud` integration** — Reads `~/.config/gcloud` named configurations (`active_config`, project, account, region, zone, service account impersonation) and reuses cached OAuth2 tokens (~45m TTL) so listing never pays `gcloud` Python startup latency.
- **Built-in GCP Services**
  - **Compute Engine (`:gce`)** — Aggregated VM list across all zones, IAP SSH handoff (`s`), start (`S`), stop (`x`), reset (`R`), delete (`D`).
  - **Cloud Run (`:run`)** — Services across all regions (`locations/-`), revision & traffic summary, open URL (`o`), delete (`D`).
  - **Cloud Run Jobs (`:jobs`)** — Jobs across all regions with execution drill-down (`Enter` / `Backspace`), execute job (`e`), cancel/delete execution (`x` / `D`), per-execution log tail (`l`), delete job (`D`).
  - **Cloud Build (`:build`)** — Recent builds across all regions (`locations/-` with global fallback), open console log URL (`o`), retry (`R`), cancel active build (`x`), scoped build logs (`l`).
  - **Cloud Storage (`:gcs`)** — Bucket list with hierarchical prefix/object drill-down (`Enter` / `Backspace`), inline UTF-8 text preview (≤64 KiB), delete object (`D`).
  - **GKE Clusters (`:gke`)** — Clusters across all regions/zones, `get-credentials` (`k`), optional `k9s` handoff (`K`).
  - **Cloud Logging (`:logs` + `l`)** — Interactive Log Explorer (project-wide or scoped to any VM / Cloud Run / Job / Build) with server-side severity (`s`), time window (`t`), custom local time range (`T`), raw Cloud Logging query (`f`), chronological/newest toggle (`o`), local filter (`/`), pagination (`m`), live polling (`Space`), and full YAML entry inspection (`Enter`).
  - **Load Balancing (`:lb`, `:backends`, `:urlmaps`, `:frontends`)** — Global & regional Backend Services (NEGs, health checks, CDN/IAP/Cloud Armor, scoped HTTP LB logs), URL Maps, and Forwarding Rules.
  - **Cert Manager (`:certs`, `:certmaps`, `:dnsauth`)** — Certificate Maps with SNI hostname Entry drill-down (`Enter` / `Backspace`), Managed & Self-Managed Certificates (SANs, provisioning state, expiry), and DNS-01 Authorizations (CNAME records).
- **Safety Guardrails**
  - Automatic `PROD` badge when the active project ID matches production naming (`prod`, `prd`, `production`).
  - `--read-only` flag and runtime `:ro` toggle to block all mutating and destructive actions.
  - Confirmation modals showing the equivalent `gcloud` command; destructive actions require typing the exact resource name.
- **CLI Escape Hatch** — Every view previews its equivalent `$ gcloud ...` command in the footer; press `y` to copy it to the clipboard (OSC 52).
- **Offline Demo Mode** — Try the full UI without GCP credentials via `--demo`.

## Requirements

- Go 1.24+ (to build from source)
- Authenticated `gcloud` CLI (`gcloud auth login`) **or** Application Default Credentials (`gcloud auth application-default login`)

## Install & Run

```bash
go build -o lazygcp ./cmd/lazygcp

# Run against your active gcloud configuration
./lazygcp

# Safe read-only mode (blocks all mutations and deletes)
./lazygcp --read-only

# Override project or named gcloud configuration
./lazygcp --project my-gcp-project
./lazygcp --config staging

# Explore the UI offline with realistic mock resources
./lazygcp --demo
```

## CLI Flags

| Flag | Description |
|---|---|
| `--project <id>` | Override active GCP project ID |
| `--config <name>` | Use a specific named `gcloud` configuration |
| `--region <region>` | Override default GCP region |
| `--read-only` | Block all mutating and destructive actions |
| `--demo` | Run with offline mock GCP resources |
| `--version` | Print LazyGCP version |

## Keybindings

| Key | Action |
|---|---|
| `j` / `k` / `↑` / `↓` | Move cursor |
| `g` / `G` / `Ctrl+u` / `Ctrl+d` | Top / bottom / half-page scroll |
| `Tab` / `Shift+Tab` / `1`–`9` | Switch GCP service |
| `Enter` | Drill into container (GCS, Run Job executions, LB & Cert Manager sections/entries) or open YAML describe |
| `Backspace` / `Esc` | Step up one drill-down level / clear active filter |
| `/` | Multi-token substring filter across all table columns |
| `:` | Command palette (`:gce`, `:run`, `:jobs`, `:build`, `:gcs`, `:gke`, `:logs`, `:proj`, `:ro`, `:q`) |
| `p` | Switch GCP project or `gcloud` named configuration |
| `d` | Full-screen syntax-highlighted YAML describe (`/` search, `n`/`N` matches, `y` yank line value, `Y` copy full YAML) |
| `l` | Interactive Cloud Logging Explorer (`s` sev, `t` window, `T` timestamp range, `o` order, `f` query, `/` filter, `Enter` inspect YAML, `m` older, `Space` pause, `y` copy cmd) |
| `y` | Copy equivalent `gcloud` command to clipboard |
| `w` | Watch mode: auto-refresh active table (`15s` → `30s` → `60s` → `off`, or `:watch 20s`) with status-change alerts |
| `Z` | Toggle timestamps between Local timezone and UTC (`:tz`, `:utc`, `:local`) |
| `i` | Toggle bottom details drawer |
| `r` | Force refresh active resource view |
| `?` | Show keybindings help |
| `q` / `Ctrl+c` | Quit |

## Boundaries — What LazyGCP Will Not Do

- **No credential exfiltration or storage** — Tokens live strictly in memory and go only to official Google Cloud API endpoints.
- **No silent mutations** — Every mutating or destructive action previews its equivalent `gcloud` command, requires explicit confirmation (exact resource name for destructive ops), and is blocked under `--read-only`.
- **No silent edits to `~/.config/gcloud`** — LazyGCP reads your `gcloud` configurations read-only; it never rewrites them behind your back.
- **No telemetry or analytics** — Zero tracking, zero phone-home requests.
- **No IaC replacement** — Built for fast day-2 inspection, navigation, logs, and SSH handoffs, not replacing Terraform/Pulumi.

## Architecture & Roadmap

See [`DESIGN.md`](DESIGN.md) for the architecture, `Provider` plugin contract, authentication bridge, hard boundaries, and planned roadmap.

## Note on How This Was Built

Yes, this project is **openly vibe-coded** with AI assistance—built to scratch a real day-to-day GCP itch, with real unit tests, PTY verification, and strict safety guardrails. Read the code, run `--read-only` if you want extra peace of mind, and PRs/issues are welcome.

## Disclaimer & License

Independent open-source project; not affiliated with or endorsed by Google or Google Cloud.

Licensed under the [MIT License](LICENSE).
