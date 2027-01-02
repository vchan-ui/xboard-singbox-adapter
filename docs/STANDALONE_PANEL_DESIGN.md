# Standalone Node Management Panel Design

## Status

This document defines the implementation boundary for the standalone management mode. The project now includes a versioned local store, local CRUD APIs, an embedded node/user UI, sing-box config generation/check/apply/rollback, adapter-owned Core lifecycle controls, and the first usage/policy enforcement pass. CI and real Core/client acceptance status are recorded per stage below.

## Goals

Provide a genuinely usable local control plane when `XBOARD_ENABLED=false`, without requiring Xboard credentials or calling Xboard APIs. Preserve the existing Xboard-connected mode and its API behavior.

## Architecture

- Keep the Web UI bound to loopback. Remote access remains the responsibility of an HTTPS reverse proxy.
- Add a local persistent store under the configured state directory (atomic write via temporary file + rename, restrictive permissions, schema version, backup before migrations).
- Separate the two modes explicitly: Xboard mode remains panel-authoritative; standalone mode is locally authoritative. Never mix Xboard-sourced users/config with local records.
- All mutating API routes require the existing Web UI authentication and same-origin protection. Validate method, content type, request size, IDs, UUIDs, ports, protocol-specific fields, and reject unknown fields where practical.
- Never write a new sing-box config directly over the active config. Generate to a temporary file, run `sing-box check`, atomically replace only after validation, then perform a controlled process restart. On failure, retain the last known-good config and report the error.
- Do not expose sing-box Stats API or local store paths in the browser.

## Data model (v1)

### Node configuration

One local node per Adapter instance in v1:
- `id`, `name`, `enabled`
- `protocol`: vless, trojan, hysteria2, shadowsocks, vmess, tuic, anytls, socks
- `listen`, `listen_port`
- `transport`: tcp, ws, grpc, httpupgrade (only transports implemented by the existing adapter)
- `transport_settings`
- `tls_mode`: none, tls, reality (only where protocol supports it)
- protocol-specific options, with secrets write-only in API responses
- created/updated timestamps

The first release must reject unsupported protocol/transport combinations instead of silently dropping fields. It must not advertise XHTTP/H2C or other transports until the pinned Core and adapter implement and test them.

### Local users

- Numeric stable local ID, display name, UUID/password credential, enabled flag
- Optional expiry timestamp, upload/download quota bytes, speed limit, device limit
- Usage counters and timestamps
- Credentials are never returned in list responses after creation; provide an explicit rotate-credential action.

## API surface (v1)

- `GET /api/local/config` — read non-secret node configuration and capability metadata.
- `PUT /api/local/config` — validate and persist node configuration; do not apply implicitly.
- `POST /api/local/config/apply` — generate, check, atomically install, and restart sing-box.
- `GET /api/local/users` — list users with masked credentials.
- `POST /api/local/users` — create a user and return the credential once.
- `PUT /api/local/users/{id}` — update metadata/limits; credential changes use rotation.
- `DELETE /api/local/users/{id}` — remove a user and apply the resulting config safely.
- `POST /api/local/users/{id}/rotate-credential` — rotate and return the new credential once.
- `GET /api/local/capabilities` — return only verified protocol and transport combinations.

Every route must return a clear `409` in Xboard mode. No placeholder success responses.

## Implementation stages

1. Storage, validation, local config/user models, and unit tests.
2. Local API handlers with authorization, input limits, concurrency control, and integration tests.
3. Dashboard navigation and working node/user forms; surface API errors and operation state.
4. Safe sing-box config generation, check/apply/rollback, lifecycle controls, and tests against the pinned Core.
5. Usage accounting, expiry/quota enforcement, speed/device policy wiring, and live status.
6. Debian 13 VPS acceptance: create test node/user, apply, validate generated config, connect a test client, verify counters and restart/rollback behavior.

## Safety and compatibility constraints

- Existing `XBOARD_ENABLED=true` behavior must remain unchanged.
- Standalone mode must not require or contact Xboard.
- No public listener: `WEB_ADDR` remains loopback-only; use HTTPS reverse proxy for remote access.
- Destructive actions require explicit confirmation in the UI.
- Config apply must fail closed on validation errors and preserve the last known-good config.
- CI success is not equivalent to real protocol interoperability. Real client connection and traffic accounting are required before calling the panel production-ready.

## Implementation progress

### Stage 1 — local storage and models
Implemented in `local_store.go` with schema versioning, atomic writes, restrictive file permissions, and validation tests.

### Stage 2 — standalone local API
Initial API handlers are implemented in `local_api.go`:
- capabilities metadata distinguishes modeled protocols from protocols actually implemented for config generation;
- local node configuration GET/PUT;
- local user list/create/update/delete;
- one-time credential return on create and explicit credential rotation;
- local APIs return 409 in Xboard mode;
- mutating requests pass through the Web UI authentication middleware and Origin validation.

Integration tests are in `local_api_test.go`. Config apply remains deliberately disabled: this stage stores and validates definitions only. It does not generate or activate sing-box configuration.

### Stage 3 — initial standalone management UI and hardening

Implemented:
- Standalone-only navigation and node/user management views in `web/index.html`; Xboard mode hides the standalone controls.
- Node form reads and saves local node definitions through the local API. It clearly states that saving does not generate or apply a sing-box config.
- User list/create/edit/delete and credential rotation are connected to local API routes.
- User editing uses a structured dialog with expiry, quota, speed and device-limit fields.
- One-time credential reveal can be copied or dismissed and replaces any earlier reveal.
- Xboard-only sync/start/stop/restart controls are hidden in standalone mode.
- Local store mutations now run under one lock via `LocalStore.Update`, preventing concurrent user creation from allocating duplicate IDs or losing updates.
- API updates support clearing expiry with JSON null and preserve write-only TLS/transport secrets; redaction and restoration include nested arrays.
- Added integration coverage for concurrent user creation, update/delete, expiry clearing, and secret redaction/round-trip.

### Stage 4.1 — standalone config generation (implemented; validation follows)

Implemented in `standalone_config.go`:
- Pure generation from the local store into sing-box JSON, without writing to the active config or starting/stopping any process.
- Initial verified generator scope: VLESS, VMess, Trojan and SOCKS; TCP, WebSocket, gRPC and HTTPUpgrade for VLESS/VMess/Trojan; SOCKS is TCP-only.
- TLS certificate paths for TLS mode; VLESS Reality over TCP only. Reality requires private key, server name, handshake host and port.
- Enabled, unexpired local users are included. Disabled and expired users are omitted.
- Loopback-only V2Ray API stats listener and user stats mapping.
- Strict rejection of unknown protocol/transport/TLS option keys and unsupported combinations.
- `GET /api/local/config/preview` returns a redacted generated preview. UUID/password/private-key values and stats user identifiers are masked. Preview does not write config files or apply/restart the core.
- The standalone node form now exposes protocol options and a Generate Preview action.

### Stage 4.2 — pinned Core config validation (implemented; CI verified)

Implemented:
- `CheckStandaloneConfig` runs the configured `SINGBOX_BIN check -c <private-temp-config>` with a 20-second timeout. The generated config is written to a mode-0600 temporary file inside a mode-0700 directory and removed after validation.
- `GET /api/local/config/validate` generates the current local config and runs the real Core checker. It returns success only after the process exits successfully; it never writes the active config, applies configuration, or restarts the service.
- Capabilities now report `config_validation: true`; the node form exposes an explicit “sing-box 校验” action and distinguishes check from preview/apply.
- CI runs the generated-config integration test after building the pinned `vchan-ui/sing-box` commit `40183dd001a07a1556ecd4994e1c2c5b87f917de`. The test matrix covers the HTTP validation endpoint plus VLESS, VMess and Trojan over TCP, WebSocket, gRPC and HTTPUpgrade, SOCKS/TCP, TLS certificate configuration, VLESS Reality over TCP, and rejection of malformed JSON.

Current boundary:
- GitHub Actions run #392 passed the pinned-Core integration matrix and the full Linux amd64, Linux arm64, Windows amd64 and Docker Compose smoke matrix. Release was skipped as intended.
- The API checks the binary configured by `SINGBOX_BIN`; packaged builds include the pinned Core from the commit above. Operators who replace that binary outside the package can change the checker version.
- Stage 4.3 apply/rollback implementation is awaiting its CI verification; independent external service-manager integration is not included.
- Hysteria2, Shadowsocks, TUIC and AnyTLS remain modeled in the store/UI but are intentionally rejected by this generator. Capability metadata reports only the initial implemented protocols.
- Earlier generator CI runs exposed and fixed a missing model field, a duplicate test fixture name, a preview credential leak in the stats user list, and a missing uTLS build tag for Reality. The final pinned-Core matrix passes.

### Stage 4.5.1 — standalone usage accounting and policy enforcement (implemented; CI verified)

Implemented in `standalone_usage.go`:
- A background worker runs in standalone mode at the configured poll interval (minimum 10 seconds) and reads per-user cumulative traffic from the loopback-only V2Ray Stats RPC.
- Upload/download deltas are persisted atomically in the local store. The last Core counters are checkpointed by UUID so a Core counter reset starts a new delta window rather than subtracting old values.
- Expired users and users reaching their combined upload/download quota are disabled automatically. The pending policy change is persisted before config application; failed application remains pending and is retried on the next worker pass.
- Automatic quota/expiry config application preserves the existing runtime state: a running adapter-managed Core is restarted with the updated config; a stopped Core remains stopped. It never starts a previously stopped Core just because a user expired.
- Standalone speed and device limits are translated to the existing sing-box fork RPCs `SyncUserSpeedLimits` and `SyncDeviceLimits`. The worker resynchronizes these policies while the managed Core is running.
- Added `GET /api/local/usage`, returning masked user records, upload/download/combined usage fields, online IPs when available, collection time, and pending-policy state. Credentials are not returned.
- The user table now displays traffic usage and online IPs. Capability metadata reports the implemented accounting and policy paths.
- Tests cover traffic delta accumulation, Core counter reset handling, quota-triggered suspension, expiry without Stats API availability, policy RPC payload construction, masked usage responses, and capability metadata.

Important boundaries:
- Traffic polling requires the adapter-managed Core and its loopback Stats API to be running. If Stats RPC is unavailable, the worker still evaluates expiry but does not fabricate traffic deltas.
- The adapter uses the custom sing-box fork's policy RPC methods; a real client session must still be used to verify speed shaping, device rejection and live IP reporting end-to-end.
- Quota/expiry enforcement changes the local user state and generated inbound user list. Enforcement is only active after the generated config is successfully applied; the persisted pending marker causes retries if that step fails.
- GitHub Actions run #443 passed Linux amd64/arm64, Windows amd64, Windows installer validation, and Docker Compose build/runtime smoke; Release was skipped. VPS acceptance and real client interoperability remain later validation steps.

### Stage 4.5.2 — real Core policy RPC integration (implemented; CI verified)

The first real-Core integration pass addresses an enforcement gap found during source-level review of the pinned fork:

- `SyncDeviceLimits` updates only per-user limits. The Core admission controller intentionally fails open until it receives a fresh device/IP snapshot through `SyncDeviceState`; sending limits alone did not activate standalone device-count enforcement.
- The standalone worker queries the Core's live `QueryOnlineIPs` snapshot, maps UUIDs back to local user IDs, and sends `SyncDeviceState` with the current per-user IP set and device limit. If the online-IP query fails, it falls back to `SyncDeviceLimits` without fabricating a fresh snapshot.
- Speed policies use `SyncUserSpeedLimits`.
- Added a conditional integration test that starts the exact pinned sing-box binary built by CI and exercises `QueryStats`, `QueryOnlineIPs`, `SyncUserSpeedLimits`, `SyncDeviceState`, and `SyncDeviceLimits` over the real Core gRPC server.

Validation:
- GitHub Actions run #450 passed the Linux amd64 pinned-Core integration step and the platform build/packaging matrix; Release was skipped.
- This stage verifies real Core RPC registration and policy callback acceptance. It does not yet prove client traffic shaping or device-limit rejection.

### Stage 4.5.3 — authenticated client traffic policy integration (implemented; CI verified)

Added a second pinned-Core integration test that starts one real VLESS server Core and two real VLESS client Core processes:

- Client processes bind distinct loopback source addresses (`127.0.0.2` and `127.0.0.3`) so the server sees two distinct source IPs, rather than two connections from one device address.
- Transfers a generated HTTP payload in both directions through the authenticated VLESS tunnel with a 1 Mbps per-user speed policy and asserts that both upload and download take materially longer than an unshaped local transfer.
- Holds a live session from the first source IP, checks that `QueryOnlineIPs` reports that address, and verifies a second unique source IP is rejected when the device limit is one.
- Queries the real Core per-user traffic counters after the transfers and asserts both uplink and downlink are non-zero.
- The test is wired into the Linux amd64 pinned-Core CI validation command.

Validation boundary:
- GitHub Actions run #453 passed the real client integration on Linux amd64 and the Linux amd64/arm64, Windows amd64, installer validation, and Docker Compose smoke matrix; Release was skipped.
- The speed assertions are deliberately integration-level timing checks, not a benchmark or precise throughput guarantee. They verify that the configured policy has a measurable effect in this local CI environment.
- The device test covers one Core process and two source IPs. It does not prove globally atomic device admission across multiple independent Core nodes.
- No VPS deployment, external client acceptance, Xboard connection, or Release is performed by this stage.

### Stage 4.5.4 — policy synchronization observability (implemented; CI verified)

- Persisted `policy_sync_updated_at` as the last successful Core policy synchronization time and `policy_sync_error` as the current/most recent failure.
- A failed RPC attempt does not advance the last-success timestamp. A later successful sync clears the error and advances the timestamp.
- The standalone usage API exposes both fields, and the user panel displays the last successful sync and any current sync error.
- Policy synchronization now occurs after an automatic expiry/quota config apply, so if that apply restarts the managed Core, speed and device state are pushed to the newly started process during the same worker cycle.
- If online-IP retrieval fails, the adapter records a partial synchronization error even when the fallback device-limit RPC succeeds; this makes the stale device snapshot visible instead of silently presenting a fully healthy status.
- If the saved node is absent or disabled when expiry/quota enforcement becomes pending, the worker stops only an adapter-managed Core child before clearing the pending marker. If stopping that child fails, the marker remains pending and the worker reports the error. It never stops an externally managed Core service.
- Policy sync error text is truncated at a valid UTF-8 boundary.

Validation boundary:
- Persistence/recovery and API exposure passed in GitHub Actions run #459. The additional disabled-node safety and UTF-8 truncation regression tests are being validated in runs #461–#462.
- This is operational visibility, not a guarantee of globally atomic device admission across multiple Core instances.
- No VPS deployment, Xboard connection, or Release is performed.

### Stage 4.4 — standalone Core lifecycle and runtime status (implemented; CI verified)

Implemented:
- Added standalone-only Core status endpoint `GET /api/local/core/status`, reporting whether the adapter owns a running child, PID, start time, uptime, rollback availability, and the last child exit/error.
- Added explicitly confirmed `POST /api/local/core/start`, `/stop`, and `/restart` operations. The operations share the config-apply mutex so apply/rollback and lifecycle actions cannot race.
- Stop uses the adapter-owned process handle and the existing graceful-interrupt/timeout/kill path. No process-name scan, `systemctl`, or external service-manager operation is performed.
- The child wait handler records its last exit result and error. Starting an already-running child is rejected instead of spawning a duplicate.
- The standalone dashboard now shows Core state/PID, start time/uptime, rollback availability, last exit/error, and lifecycle controls with explicit confirmation.
- Added API tests for status, confirmation requirements, and Xboard-mode 409 gating.

Current boundary:
- The status API reports only the child process created by this Adapter. An externally managed sing-box process is intentionally reported as not managed/not running by this panel.
- Core version reporting and external systemd integration are not included in this stage.
- GitHub Actions run #425 passed Linux amd64/arm64, Windows amd64, Windows installer validation, and Docker Compose runtime smoke; Release was skipped. VPS/client acceptance remains separate.

### Stage 4.3 — transactional config apply and rollback (implemented; CI verified)

Implemented in `standalone_apply.go`:
- Explicitly confirmed `POST /api/local/config/apply` regenerates the saved standalone config and runs the pinned/configured Core `check` before touching the active config.
- The active config is written with a same-directory temporary file, restrictive permissions, file sync and atomic rename. The previous active file is preserved as `SINGBOX_CONFIG_PATH.backup`.
- Apply starts/restarts only the sing-box child process owned by this adapter. If activation fails, the active file and previous backup are restored; if the old managed process had been running, the adapter attempts to restart it with the restored config.
- Explicitly confirmed `POST /api/local/config/rollback` validates the backup with sing-box before swapping it into place. The current config becomes the next rollback point. Failed rollback restores both files and attempts to recover the previous managed process.
- Apply and rollback operations are serialized. Xboard mode remains blocked with HTTP 409. The UI includes explicit confirmation prompts and separate apply/rollback actions.
- Transaction tests cover successful backup/install, failed apply recovery, first-install failure cleanup, rollback swapping, failed rollback recovery, and missing confirmation.

Current boundary:
- GitHub Actions run #413 passed: Go tests, pinned-Core validation, Linux amd64/arm64 builds, Windows amd64 build, Windows installer validation, and Docker Compose build/runtime smoke. Release was skipped as intended.
- The lifecycle controller manages only a child process started by this adapter. It does not control an external systemd-managed sing-box process. A port conflict or immediate Core exit causes the config transaction to roll back.
- A successful CI transaction test does not prove actual VPS service recovery or client connectivity. VPS acceptance remains a later stage.
- The backup is a single previous-version rollback point; each successful apply replaces it with the config that was active immediately beforehand.

## Current known gaps

- Node save persists definitions; config generation, redacted preview, pinned-Core validation, transactional apply/rollback, adapter-managed Core lifecycle, standalone usage accounting and policy RPC wiring are implemented.
- `implemented_protocols` and `implemented_transports` report only generator-supported combinations, and each advertised protocol/transport combination passes the pinned-Core validation matrix.
- Standalone traffic accounting, quota/expiry suspension and speed/device policy RPC wiring are implemented and CI verified in run #443; real-client enforcement checks remain pending.
- Latest full validation commit `783a1c46b403887f0c0df2d9bd445df20a61b13d` passed GitHub Actions run [#413](https://github.com/vchan-ui/xboard-singbox-adapter/actions/runs/52925971860): Go tests, pinned-Core protocol checks, Windows installer validation, Linux amd64, Linux arm64, Windows amd64, and Docker Compose build/runtime smoke all succeeded; Release was skipped as intended.
- The UI still needs browser-level smoke testing and accessibility review. VPS acceptance and real client interoperability remain pending.


### Stage 4.5.5 — safe disabled-node handling and status hardening (implemented; CI pending)

- Corrected the expiry/quota pending path for a missing or disabled node: stop only the adapter-owned sing-box child before clearing the pending marker, so an old active config cannot continue serving users after the node is disabled.
- If the managed child cannot be stopped, keep the pending marker and return an operational error for retry/visibility. External systemd-managed Core processes remain untouched.
- Policy sync error messages are truncated without breaking UTF-8.
- Added regression tests for disabled-node pending cleanup and UTF-8-safe error truncation.
- CI validation initially exposed a test-fixture validation error (the disabled-node fixture omitted its required display name); a corrected fixture is committed and its rerun is pending. No VPS deployment, Xboard connection or Release is performed.


### Stage 4.5.6 — policy lifecycle recovery regression coverage (implementation added; CI pending)

- Added a persistence/restart regression test that reopens the local store between traffic samples and confirms the persisted Core counter checkpoint prevents double-accounting after a Core/adapter restart.
- Added a failed automatic policy-apply test using an unavailable Core binary and verifies that the pending marker remains set for retry rather than being cleared on validation failure.
- These tests complement the existing quota/expiry accounting and transactional config apply/rollback tests. They do not yet simulate a full production VPS process crash/recovery cycle.
- CI validation is pending. No VPS deployment, Xboard connection or Release is performed.


### Stage 4.5.7 — real Core config lifecycle integration (implementation added; CI pending)

- Added an integration test that uses the exact pinned sing-box binary from CI and the adapter's real standalone apply/rollback methods.
- The test starts an adapter-managed Core from an initial generated config, applies a changed listen port (requiring the old child to stop and a new child to start), verifies the Stats RPC becomes available again, then rolls back to the previous config and verifies the Core is running with the original listen port.
- It asserts that the active and rollback config files are exchanged as expected. This is a local CI integration test, not a VPS deployment or an external client acceptance test.
- The test is wired into the Linux amd64 pinned-Core validation step. Full CI is pending.
