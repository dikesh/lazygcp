# LazyGCP Design Document

## 1. Problem & Goals

Working with Google Cloud Platform splits engineers between two slow extremes:
- **Cloud Console (Web UI):** Discoverable, but heavy, click-intensive, and slow to jump across projects or drop into an SSH session.
- **`gcloud` CLI:** Scriptable and authoritative, but verbose for exploratory workflows and slow to invoke repeatedly due to Python startup overhead (~0.5–2s per call).

**LazyGCP** aims to be a `k9s`-style terminal UI for GCP with four core design goals:
1. **Fast reads via direct APIs** — Call GCP REST APIs directly from Go; never shell out to `gcloud` for listing or inspecting resources.
2. **Zero-friction auth** — Reuse the user's existing `~/.config/gcloud` configurations out of the box without forcing separate credential setup.
3. **Safe by default** — Make the active project unmistakable (especially production), gate mutations behind explicit confirmation, and support a hard read-only mode.
4. **Composable with existing workflows** — Hand off interactive sessions cleanly (`tea.ExecProcess`) and expose the equivalent `gcloud` command for every resource and action.

### Non-Goals & Hard Boundaries (What LazyGCP Must Never Do)
1. **Never persist, log, or transmit credentials/tokens** outside official Google API endpoints—OAuth2 tokens exist strictly in memory and are never written to disk, crash output, or clipboard.
2. **Never mutate cloud state silently** — No auto-confirm flags, no hidden side effects on browse/inspect, and every `ActionMutate`/`ActionDestructive` MUST honor `--read-only` and show the exact equivalent `gcloud` command before execution.
3. **Never silently rewrite `~/.config/gcloud`** — Local `gcloud` configurations are treated as read-only input unless a future feature introduces an explicit, confirmed "activate config" action.
4. **Never collect telemetry, analytics, or check remote servers** other than the user's configured GCP APIs.
5. **Never auto-generate UIs for all 150+ GCP services** — Each provider must be intentionally curated for daily operator workflows, not a generic JSON tree browser.
6. **Never replace Infrastructure-as-Code** — Complex provisioning, IAM policy authoring, and multi-resource deployments belong in Terraform/Pulumi, not a TUI.

---

## 2. Architecture

```mermaid
flowchart TB
    CLI["cmd/lazygcp (CLI flags + bootstrap)"] --> UI["internal/ui (Bubble Tea v2 Model)"]
    UI --> Cache["In-Memory TTL Cache (project, service, path)"]
    UI --> Resource["internal/resource (Provider & Action Contracts)"]
    Resource --> GCE["services/compute"]
    Resource --> Run["services/run"]
    Resource --> GCS["services/storage"]
    Resource --> GKE["services/gke"]
    Resource --> Logs["services/logs"]
    Resource --> Demo["services/demo (--demo)"]
    GCE & Run & GCS & GKE & Logs --> Auth["internal/auth (gcloud INI + cached OAuth2 TokenSource)"]
    Auth --> GCP["GCP REST APIs (google.golang.org/api)"]
    UI -. "tea.ExecProcess" .-> GcloudBin["gcloud / k9s interactive handoffs"]
```

### Package Layout

| Package | Responsibility |
|---|---|
| `cmd/lazygcp` | CLI flag parsing, `gcloud` config resolution, live vs. demo dependency wiring |
| `internal/auth` | `~/.config/gcloud` INI parser, active `Scope`, cached `oauth2.TokenSource`, Cloud Resource Manager project discovery |
| `internal/resource` | Service-agnostic data & action contracts (`Provider`, `Item`, `Action`, `Column`, `Field`) |
| `internal/services/*` | Self-contained GCP service implementations (Compute, Cloud Run, GCS, GKE, Logging, Demo) |
| `internal/ui` | Bubble Tea v2 root model, Lipgloss v2 theme, responsive split table + inspector, YAML highlighter, modals, log viewer |

---

## 3. Core Provider Contract

Every GCP service implements `resource.Provider` in `internal/resource/types.go`, keeping the TUI shell completely decoupled from individual GCP APIs:

```go
type Provider interface {
    ID() string
    Name() string
    Aliases() []string
    Columns(path string) []Column
    List(ctx context.Context, scope auth.Scope, path string) ([]Item, error)
    Describe(ctx context.Context, scope auth.Scope, item Item) (any, error)
    Actions(scope auth.Scope, item Item) []Action
}
```

### Key Design Choices
- **`path` parameter on `Columns` and `List`:** Supports hierarchical drill-down (e.g., GCS buckets → prefixes → objects; future Cloud Run service → revisions or GKE cluster → node pools) without special-casing in the TUI loop.
- **Four `ActionKind` tiers:**
  - `ActionRead` — Immediate execution (copy URI, open URL).
  - `ActionExec` — Suspends the TUI cleanly via `tea.ExecProcess` and restores exact state on exit (`gcloud compute ssh`, `gcloud container clusters get-credentials`, `k9s`).
  - `ActionMutate` — Non-destructive state change (`Start instance`); requires `y`/`Enter` confirmation and is blocked in `--read-only` mode.
  - `ActionDestructive` — Irreversible or service-impacting (`Stop`, `Reset`, `Delete`); requires typing the exact resource name and is blocked in `--read-only` mode.
- **First-class `GcloudCmd`:** Every `Item` and `Action` carries its equivalent `gcloud` command slice, automatically powering the footer preview, confirmation modal preview, and `y` clipboard copy.

---

## 4. Authentication & Context Bridge

A common failure mode in Go GCP tools is the split between `gcloud auth login` (CLI user creds) and `gcloud auth application-default login` (ADC).

`internal/auth` bridges both:
1. Reads `CLOUDSDK_CONFIG` (default `~/.config/gcloud`), `active_config` (or `CLOUDSDK_ACTIVE_CONFIG_NAME`), and `configurations/config_<name>` INI files to extract `project`, `account`, `region`, `zone`, and `impersonate_service_account`.
2. Builds a thread-safe cached `oauth2.TokenSource` per `(config, account, impersonateSA)` tuple:
   - Uses ADC when no specific named config, account, or impersonation is active and ADC is present.
   - Otherwise calls `gcloud auth print-access-token` **once** and caches the token via `oauth2.ReuseTokenSourceWithExpiry` (~45m TTL, refreshing 5m before expiry).
3. Attaches `option.WithQuotaProject(scope.Project)` (`X-Goog-User-Project`) so APIs requiring a billing/quota project work seamlessly when switching projects.
4. Switching projects (`p`) resets cached token sources, clears drill-down paths, and refreshes the active view.

---

## 5. Caching, Filtering & Layout Invariants

- **Stale-while-revalidate cache:** Per-`(project, providerID, path)` in-memory cache with a 60s TTL. Switching tabs renders cached data immediately; `r` forces a live refresh. Footer always displays exact sync age (`synced Xs ago`).
- **Multi-token client-side filtering:** `/` matches space-separated case-insensitive tokens across name, location, status, and all column values.
- **Responsive layout:** Right-hand inspector pane renders alongside the table on terminals ≥96 columns wide (toggleable via `i`) and collapses automatically on narrower terminals. Table columns allocate space using `MinWidth` + proportional `Weight` with ANSI-safe truncation.

---

## 6. Roadmap

### v0.1 (Implemented)
- `gcloud` config parser, cached OAuth2 token bridge, project/config switcher (`p`)
- Compute Engine (`:gce`), Cloud Run (`:run`), Cloud Storage (`:gcs` with prefix drill-down), GKE (`:gke`), Cloud Logging (`:logs` + scoped `[l]` tailer)
- Split table + inspector, YAML describe viewport (`d`), `:` command palette, `/` filter, prod guardrail badge, `--read-only` / `:ro`, destructive name confirmation, OSC 52 clipboard copy (`y`), `--demo` mode

### v0.2 (Next Core Services & Deeper Drill-Downs)
- **Cloud SQL (`:sql`)** — List instances, inspect replicas/backups, connect via `gcloud sql connect` / Cloud SQL Auth Proxy handoff
- **Secret Manager (`:secrets`)** — List secrets & versions, copy latest secret value (with opt-in reveal confirmation)
- **IAM & Service Accounts (`:iam`)** — Inspect project IAM bindings, search by member/role, list service accounts & keys
- **Deeper drill-downs** — Cloud Run service → revisions & traffic split; GKE cluster → node pools; GCE serial port logs & IAP TCP port-forwarding (`-L`)
- **User config file** (`~/.config/lazygcp/config.yaml`) — Custom production project regexes, default service tab, color themes, favorite projects

### v0.3 (Scale & Power-User Workflows)
- **Cloud Asset Inventory global search (`Ctrl+K`)** — Instant cross-service, cross-project resource lookup via `searchAllResources`
- **Real-time gRPC Log Streaming** — Upgrade `[l]` from 3s polling to Cloud Logging `TailLogEntries` bidirectional stream with severity filter chips
- **GCS downloads & uploads** — Save objects locally, stream-preview compressed/structured files, multi-select bulk delete
- **Artifact Registry (`:ar`)** & **Pub/Sub (`:pubsub`)** providers

### v1.0 (Polish & Distribution)
- Homebrew tap, GoReleaser binaries (Linux/macOS/Windows), Nix flake, AUR package
- Plugin/custom-action hooks (user-defined shell commands bound to resource types in `config.yaml`)
- Background multi-project health summary and audit log of executed mutations
