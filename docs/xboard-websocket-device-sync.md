# Xboard WebSocket device synchronization

## Scope

This document records the Xboard WebSocket contract used by the adapter before implementing device admission. It is intentionally a protocol specification, not a claim that device-limit enforcement is already active.

## Server-side contract verified in Cedar/Xboard

The node WebSocket worker accepts a WebSocket connection and authenticates a standalone node with query parameters:

- `token`: Xboard `server_token` (the panel's node-WebSocket shared token)
- `node_id`: numeric Xboard node ID

This credential is distinct from the per-node `XBOARD_SERVER_TOKEN` used by the UniProxy HTTP endpoints unless an operator deliberately configures them to the same value. The adapter must therefore use a separate setting such as `XBOARD_WS_TOKEN`; it must never silently reuse the HTTP token.

After authentication the server sends:

- `auth.success` with `data.node_id`
- `sync.config`
- `sync.users`
- `sync.devices` with `data.users`

The server sends `ping` heartbeats. The client must answer with `pong`.

The node may send:

- `request.devices` to request a fresh global device snapshot
- `report.devices` with `data.devices` (or a user-ID keyed object) to report the node's current IP snapshot
- `node.status` for status reporting

Messages use the envelope:

```json
{
  "event": "event.name",
  "data": {},
  "timestamp": 1730000000
}
```

## Device snapshot semantics

Xboard stores device entries in Redis hashes keyed by user ID. Each field is `<node_id>:<ip>`; values are timestamps. Device identity is deduplicated by normalized IP across nodes, and records expire after 300 seconds. `sync.devices` returns a user-ID keyed map of active IP arrays.

Consequences:

1. A node must treat the snapshot as a global, cross-node view, not merely its local connections.
2. IPs must be normalized before comparison (including IPv4-with-port and bracketed IPv6-with-port forms).
3. A user's already-present IP is not a new device and must remain admissible when the limit is reached.
4. Empty or missing `sync.devices` entries must not be interpreted as a globally empty snapshot unless the event contract explicitly represents a full snapshot.
5. On reconnect, request a fresh snapshot before enforcing a new-device decision. While the snapshot is unavailable or stale, fail open for existing sessions and do not claim strict global enforcement.
6. The current Xboard WebSocket handler clears that node's previous device records when the node reconnects, then pushes the current snapshot. The adapter must report its local active IPs after authentication so its records are repopulated.

## Required adapter lifecycle

The implementation should:

- maintain one reconnecting WebSocket session per configured Xboard node;
- authenticate with the separate WebSocket token and node ID;
- validate `auth.success` and reject mismatched node IDs;
- answer `ping` with `pong`;
- send `request.devices` after authentication;
- atomically replace the cached global snapshot only after a valid `sync.devices` event;
- request a fresh snapshot after reconnect;
- send `report.devices` using the same user-ID keyed IP format, then request `sync.devices` periodically so other nodes see changes even when the panel only schedules a push to the reporting node;
- expose snapshot age/readiness to the Core admission layer;
- avoid blocking the WebSocket read loop on Core calls;
- reconnect with bounded exponential backoff and context-aware shutdown.

## Admission contract for the Core

The Core admission layer must receive, per user:

- Xboard numeric user ID;
- configured device limit;
- current source IP;
- a fresh global IP snapshot;
- snapshot freshness/readiness.

Admission should allow an IP already present in the global set. For a new IP, it should compare the global unique-IP count with the configured limit. A stale or unavailable snapshot must not be treated as authoritative. A local in-memory check alone cannot guarantee atomic admission across multiple nodes; strict race-free enforcement requires a server-side atomic reservation/check operation or a documented consistency limitation.

## Acceptance tests

- authenticated connection receives `auth.success`;
- wrong token and wrong node ID are rejected;
- ping receives pong;
- `sync.devices` replaces, rather than merges with, the prior full snapshot;
- IPv4, IPv6, IPv4:port, and [IPv6]:port normalize correctly;
- an IP already present on another node is allowed at the device limit;
- a new IP is rejected at the limit when the snapshot is fresh;
- stale snapshot is never treated as an empty authoritative set;
- reconnect requests a new snapshot and reports local devices;
- disconnect/reconnect does not leak goroutines or retain stale readiness.

## Current implementation status

The Adapter now implements the node WebSocket client, authentication, ping/pong, snapshot requests, full snapshot replacement, periodic local `report.devices`, and reconnect. It forwards the snapshot plus each user’s device limit to a custom sing-box Stats gRPC method. The Core applies per-node admission checks to authenticated TCP and UDP routes and reserves new IPs locally until the connection closes.

The Core fails open when the snapshot is older than 90 seconds. Local reservations prevent same-node races, but the panel does not expose an atomic cross-node reservation API; simultaneous first connections from different nodes can still exceed the limit briefly. A live Xboard + multi-node integration test is still required before treating this as production-verified.
