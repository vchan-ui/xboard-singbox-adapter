# Connection Identity Tracking (Phase 1)

Status: Phase 1 implementation is in progress on PR #7. The Adapter receiver and optional patched sing-box producer are committed; CI build and end-to-end protocol verification are still pending.

## Goal

Add a reliable, protocol-neutral connection event stream to the Xboard Sing-box Adapter so later phases can report online IPs and enforce per-user device and bandwidth policies. Keep sing-box as the only proxy core. Do not claim that Linux `tc` alone can identify users.

## Verified baseline

- The adapter currently builds sing-box v1.12.0 (see `Dockerfile` and `go.mod`).
- Xboard's `user` response includes `id`, `uuid`, `speed_limit`, and `device_limit`.
- The adapter currently configures each sing-box user's `name` as the user's UUID for VLESS, VMess, Trojan, TUIC, AnyTLS, and Shadowsocks; SOCKS uses the UUID as username.
- sing-box v1.12.0 protocol handlers expose authenticated identity and source metadata at different points. VLESS/VMess/Trojan resolve an authenticated user index; TUIC/Hysteria2 resolve an authenticated user index; AnyTLS and SOCKS obtain the authenticated username. This is useful evidence for an instrumentation point, but does not establish uniform coverage for every transport or UDP session.
- Current adapter traffic reporting uses V2Ray Stats counters keyed by UUID. It does not expose remote IPs.

## Event contract

The instrumented core must emit events only after successful authentication:

```go
type ConnectionEvent struct {
    UserUUID   string
    InboundTag string
    Protocol   string
    SourceIP   netip.Addr
    Transport  string // tcp or udp
    SessionID  string // stable for the lifetime of one authenticated session
    OpenedAt   time.Time
    ClosedAt   *time.Time
}
```

Requirements:

1. Resolve `UserUUID` to the exact UUID configured in `users[].name`; do not use array position as a durable user identity.
2. Normalize IPv4 and IPv6 with `net/netip`; reject invalid, unspecified, and loopback addresses from Xboard online-device reporting unless explicitly enabled for local tests.
3. Emit open and close events exactly once per session. Handle failed authentication, reconnects, UDP association lifetimes, and core shutdown without leaking active sessions.
4. Keep the event callback non-blocking. Use a bounded queue; expose dropped-event counters and fail visibly rather than silently losing state.
5. Do not log UUIDs, passwords, tokens, or full connection payloads.
6. Keep the feature disabled unless the running sing-box binary advertises the matching event API/version. An uninstrumented stock binary must never be treated as if it supplies reliable IP attribution.

## Instrumentation strategy

Use a pinned, reproducible sing-box v1.12.0-derived build with a small maintained patch at the authenticated inbound boundary. The patch should add an optional observer interface and attach it to the same context/metadata path used by the inbound handlers. Keep the patch isolated and documented so upstream rebases are reviewable.

The adapter consumes events through a local-only IPC interface (prefer a Unix domain socket on Linux; a loopback-only authenticated local endpoint is an alternative). The IPC schema must be versioned. Do not expose this event feed on a public interface.

A stock upstream binary does not currently provide this adapter event feed. Therefore phase 1 is not complete until the patched binary, adapter consumer, protocol tests, and a real integration test all pass.

## Protocol coverage gates

Test each supported protocol independently: VLESS, VMess, Trojan, SOCKS5, Shadowsocks, TUIC, AnyTLS, and Hysteria2.

For each protocol, prove:
- the correct Xboard UUID is associated after successful authentication;
- the source IP is the actual client peer address (including IPv6);
- TCP and UDP session lifecycle semantics are explicit;
- failed authentication creates no user event;
- reconnect and concurrent-session accounting is correct.

Shadowsocks, TUIC, Hysteria2, and AnyTLS require special attention because their authentication/session boundaries differ from the UUID-indexed VLESS/VMess/Trojan path. Do not mark them supported based solely on a successful proxy connection.

## Later phases (not implemented here)

- Phase 2: aggregate active source IPs per Xboard user and POST `/server/UniProxy/alive`; reconcile stale sessions and use Xboard TTL behavior.
- Phase 3: consume device limits and enforce new-session admission in the authenticated connection path. Xboard's `/alivelist` reports counts, not source IPs.
- Phase 4: enforce per-user bandwidth limits in the data path. Determine the exact `speed_limit` unit/semantics from the target Cedar version before translating it into a rate. Kernel `tc` may assist only when a correct per-user traffic classifier exists.

## Acceptance criteria for phase 1

- Unit tests for event normalization, identity mapping, duplicate open/close, reconnect, IPv4, and IPv6.
- Integration tests for all eight configured protocol types, with explicit unsupported cases if a protocol cannot provide trustworthy identity.
- Linux test proving the adapter receives the correct user UUID and source IP from the patched core.
- No change to existing traffic accounting or subscription URL behavior.
- CI builds both adapter and pinned patched sing-box artifact reproducibly.
- Documentation clearly distinguishes implemented, experimental, and unsupported features.



## Source audit: sing-box v1.12.0

The v1.12.0 source audit confirms a more central integration point than patching eight protocol handlers independently:

- `adapter.ConnectionTracker` receives the authenticated `InboundContext` for routed TCP and packet connections.
- `route.Router.AppendTracker` registers trackers, and `route/route.go` calls `RoutedConnection` / `RoutedPacketConnection` after inbound authentication and route selection.
- At that point, `InboundContext` contains `Inbound`, `InboundType`, `Source`, `Network`, and (where the inbound supports named users) `User`.
- A tracker can wrap the returned `net.Conn` / `N.PacketConn` and observe its close lifecycle. This can avoid duplicating protocol-specific event code. It still needs explicit handling for route failures, rejected connections, shutdown, and UDP association semantics.

### Authentication metadata verified in source

| Protocol | Authentication identity path | Source address available | Important caveat |
| --- | --- | --- | --- |
| VLESS | `auth.UserFromContext[int]` -> configured `users[index].Name` | Yes, in inbound metadata | TCP and packet callbacks are separate |
| VMess | `auth.UserFromContext[int]` -> configured `users[index].Name` | Yes | TCP and packet callbacks are separate |
| Trojan | `auth.UserFromContext[int]` -> configured `users[index].Name` | Yes | TCP and packet callbacks are separate |
| TUIC | `auth.UserFromContext[int]` -> `userNameList[index]` | Yes | QUIC session and UDP packet lifecycle must be tested separately |
| Hysteria2 | `auth.UserFromContext[int]` -> `userNameList[index]` | Yes | QUIC session and UDP packet lifecycle must be tested separately |
| AnyTLS | `auth.UserFromContext[string]` | Yes | The configured username must be the Xboard UUID |
| SOCKS5 | `auth.UserFromContext[string]` | Yes | Unauthenticated SOCKS users have no per-user identity; Adapter must configure username/password auth |
| Shadowsocks | Multi-user inbound: `auth.UserFromContext[int]` -> configured `users[index].Name` | Yes | Single-user inbound has no per-user name in `InboundContext`; use multi-user mode for per-Xboard-user attribution |

The protocol callbacks set the authenticated username into `metadata.User` only when the configured name is non-empty (or, for some handlers, log a numeric index as a fallback). Therefore the Adapter must explicitly configure each user's name as the exact Xboard UUID. Numeric user indexes are not acceptable as durable identifiers.

### Revised implementation direction

Prefer an optional observer implemented as a sing-box `adapter.ConnectionTracker` and registered through `Router.AppendTracker`, rather than adding separate event code to all eight protocol handlers. The tracker should:

1. Ignore events with empty `metadata.User`; never infer a user from an index or source IP.
2. Normalize `metadata.Source.Addr` to `netip.Addr` and retain the source port only for diagnostics, not Xboard device identity.
3. Emit one TCP open/close lifecycle per wrapped connection.
4. Treat UDP packet-connection lifetimes as protocol-specific sessions, not as one event per datagram; test TUIC/Hysteria2 and Shadowsocks UDP separately.
5. Expose a versioned, local-only event sink with bounded buffering and observable drops.
6. Keep the observer optional so ordinary sing-box operation is unchanged when the adapter event sink is absent.

This source audit narrowed the patch surface to the existing `adapter.ConnectionTracker` interface. PR #7 now carries `patches/sing-box-v1.12.0.patch`, which adds an optional tracker and registers it with `Router.AppendTracker` only when both `SINGBOX_CONNECTION_EVENTS_URL` and `SINGBOX_CONNECTION_EVENTS_TOKEN` are set. The Dockerfile and release workflow apply this patch to the pinned v1.12.0 source before building. The build has not yet been verified by a completed CI run, and protocol lifecycle tests remain outstanding.


## Phase 1 implementation status: event primitives

The Adapter repository now contains an isolated Go package at `connection/`:

- Versioned JSON event structure (`version=1`) with opened/closed actions.
- Validation of session ID, user UUID, inbound tag, protocol, normalized source IP, TCP/UDP transport, and timestamp.
- A session tracker that ignores duplicate opens, rejects a reused session ID with conflicting identity, and emits at most one close for an active session.
- A bounded non-blocking queue with a dropped-event counter.
- Unit tests covering IPv4, IPv6, invalid/unspecified IP, transport validation, duplicate open/close, identity conflicts, and queue overflow.

The event primitives are now connected to the Adapter process through the authenticated local HTTP receiver described below. Stock sing-box still does not emit this event feed; only the patched v1.12.0 build does so when explicitly enabled. Do not enable Xboard `/alive` reporting or device enforcement until the patched-core build and end-to-end protocol tests pass.


## Phase 1 implementation status: authenticated event receiver

The `connection/` package now also contains a local HTTP event-ingestion handler:

- Accepts only `POST /v1/events` with a bearer token.
- Requires a non-empty token at construction; the embedding process must bind it to loopback only and generate a high-entropy secret.
- Limits request bodies to 16 KiB, rejects unknown JSON fields and trailing JSON values, and validates the versioned event before enqueueing.
- Uses the existing bounded non-blocking queue. If the queue is full, it returns HTTP 429 instead of acknowledging an event that was dropped.
- Tests cover authenticated acceptance, unauthorized requests, wrong path/method, invalid and trailing JSON, queue backpressure, and missing configuration.

**Current integration boundary:** when `CONNECTION_EVENTS_TOKEN` is set, `main.go` starts the handler on `CONNECTION_EVENTS_ADDR` (default `127.0.0.1:10086`), rejects non-loopback bind addresses, and applies queued open/close events to in-memory session state. The listener is disabled when no token is configured. The matching producer is implemented as an optional patch in `patches/sing-box-v1.12.0.patch`. It posts versioned events to this endpoint with the configured bearer token using a bounded asynchronous queue. The Dockerfile and release workflow apply the patch before building sing-box. CI and live protocol verification are pending. No Xboard `/alive` calls, device enforcement, or per-user rate limiting are enabled.
