# Local channel between the app and the agent

The desktop app has no network privileges. It asks the privileged agent, `cavevpn-agent`, over a local channel. There is no TCP port.

The message shapes live in [`packages/contracts/v1`](../packages/contracts/v1). `commands.json` lists every command with its request, response and an example. Run `python3 tools/gen_types.py` after changing a schema.

## Transport

| Platform | Address |
|---|---|
| Linux | `/run/cavevpn/agent.sock` |
| macOS | `/var/run/cavevpn/agent.sock` |
| Windows | `\\.\pipe\cavevpn-agent` |

- `CAVEVPN_AGENT_SOCKET` overrides the address in development builds and in the lab. Release builds of the desktop app ignore it.
- Messages are UTF-8 JSON, one object per line. A connection stays open and can carry several requests at once. Match answers by `requestId`.
- A request line may be up to 64 KiB. `exits.inspect` may be up to 2 MiB on the wire, for 1 MiB of profile text. A response line may be up to 1 MiB.
- The agent answers within 2 seconds. Longer work returns an operation immediately and continues through events.

## Who may connect

The agent asks the operating system who is on the other end. It accepts root and the user IDs recorded at installation, and nothing in a message can change that. Everyone else gets `PERMISSION_DENIED` and the connection closes.

## Requests

| Kind | Rule |
|---|---|
| `read` | Changes nothing. Needs no revision. |
| `mutate` | Needs `expectedRevision` and `idempotencyKey`. The answer carries the result. |
| `operation` | Same as `mutate`, and the answer carries an `operationId`. Accepted does not mean finished. |

- An unknown major `schemaVersion` is refused with `SCHEMA_UNSUPPORTED` before anything happens.
- The revision grows only when an accepted command changes stored settings or the requested connection. Opening a file, running a check, a dry run and gateway administration leave it alone.
- A wrong `expectedRevision` is refused with `STALE_REVISION`. Every response carries the current `revision`.
- The same key with the same payload returns the same answer, also after an agent restart. The same key with another payload returns `CONFLICT`.
- `gatewayAdmin.request` can carry a password. Keep its idempotency record in memory only and never write its payload, or a hash of it, to disk.
- When a client disconnects, accepted work continues. It is never repeated.

## Events

Send `core.snapshot` with `"subscribe": true`. The answer holds `streamId` and `sequence`, and events on that connection start at the next sequence number.

A subscriber sends the same command again with `"visible": false` when its window is hidden, and with `true` when it returns. This never creates a second subscription. A missing value counts as visible. While no subscriber is visible, the agent samples less often.

If a sequence number is missing, or `streamId` changes, drop what you have and ask for a new snapshot. The agent keeps a bounded queue for each subscriber. It may merge `metrics.tick`. It never drops an event marked `terminal`: if a subscriber cannot keep up, the agent closes the connection instead.

## Errors

An error carries a `reasonCode`, optional `safeParams`, `retryable` and `nextAction`. It never carries text from the operating system. The app translates the codes.

## Joining things

- **Your own exit server.** `exits.deviceKey` creates this computer's key and returns only the public part, because the server needs it before it can write the import file. `exits.inspect` with the format `cavevpn-exit` then matches the file to that key.
- **A home gateway.** `invite` in `gateway.inspect` and `gateway.enroll` is either the public invitation text or a handle from `exits.inspect` with the format `gateway-invite`.
- **Gateway administration.** `gatewayAdmin.open` opens the pinned channel and nothing more. Signing in is `POST /v1/session` through `gatewayAdmin.request`. The agent keeps cookies and CSRF tokens in memory and never returns them. `ifMatch` and `idempotencyKey` inside the request are the gateway's own, not the agent's: create one key for each thing the person does and reuse it on a retry. Query values for a `GET` travel in `body`.
- **Editing an exit.** `exits.save` needs a `handle` for new content. With `replaceExitId` and no `handle` it changes only the label, location and cost note.
- **Comparing exits.** `exits.measure` makes a real WireGuard handshake without touching routes. It runs only when the person asks, at a limited rate. It skips the exit in use, because a second handshake with the same key would disturb it, and it is refused while a strict guard is active.
- **Exit address.** `exits.confirmIp` accepts the address the agent measured itself. The app never sends an address.
- **Fingerprints.** Every part shows a public key through [`internal/fingerprint`](../internal/fingerprint/fingerprint.go), so the text is the same on both sides.

## Modules inside the agent

The engine owns the socket, revisions, idempotency and connection state. Other features register handlers through [`internal/agentapi`](../internal/agentapi/agentapi.go).

| Commands | Owner |
|---|---|
| `core.*`, `networks.*`, `personalRules.*`, `capabilities.*`, `operations.*`, `profiles.*`, `exits.*`, `favorites.*`, `preferences.*`, `filters.*`, `resolver.*`, `exceptions.*`, `connection.*`, `policy.*`, `health.*`, `dns.explain`, `recovery.*`, `service.*` | Engine |
| `gateway.*`, `gatewayAdmin.*` | Gateway client module |
| `metrics.*`, `history.*`, `diagnostics.*` | Telemetry module |
| `updates.*` | Updates module |
