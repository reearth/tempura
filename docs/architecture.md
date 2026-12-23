# Architecture

Tempura connects two systems that already exist. Google Cloud PAM decides who gets access and for how long. Terraform providers know how to create and delete access in external products. Tempura listens for PAM grant events and calls the providers.

```
User ─▶ Google Cloud PAM ─▶ Cloud Audit Logs ─▶ Pub/Sub ─▶ Tempura (Cloud Run)
              ▲                                                 │
              └──────── reads the grant's current state ────────┤
                                                                ├─▶ Terraform provider (gRPC) ─▶ External product API
                                                                └─▶ Cloud Storage (grant state)
```

## Event flow

1. PAM writes an audit log entry when a grant is created, approved, activated, denied, revoked, withdrawn, or ended.
2. A log sink publishes the entry to a Pub/Sub topic.
3. A push subscription delivers it to `POST /api/pubsub`.
4. Tempura takes the grant's name from the entry and reads the grant's current state from the PAM API. It acts on that state, not on the content of the message.
5. Tempura provisions, revokes, or ignores the grant, depending on its state:

   | Grant state | Action |
   | --- | --- |
   | Active | [Provision](#provisioning) |
   | Denied, revoked, withdrawn, expired, ended, or failed to activate | [Revoke](#revocation) |
   | Awaiting approval, scheduled, activating, or any other state | Ignore |
   | The grant no longer exists | Revoke |

6. Tempura returns `200`, and Pub/Sub acknowledges the message. On any error it returns a non-2xx status, and Pub/Sub delivers the message again.

A local lock serializes deliveries for one grant. Across instances, the worker claims the grant with a conditional state write. Competing deliveries retry.

### Provisioning

Tempura saves each created resource in dependency order, then checks PAM again. If access has ended, Tempura removes the resources. A failed operation rolls back in reverse order. After a ten-minute lease expires, a retry can recover interrupted work.

### Revocation

A revoke during creation marks the grant for cleanup. Otherwise Tempura removes resources in reverse dependency order and keeps a completion marker without resource attributes to ignore redeliveries.

During [recovery without state](configuration.md#revoking-without-state-resource_id), new provisioning attempts retry while Tempura checks other grants for ownership conflicts.

Scheduled checks use live PAM state even when the stored expiry is missing or still in the future. They retry missed revocations and recover expired provisioning leases. Grants awaiting manual review are skipped.

## Components

| Package | Responsibility |
| --- | --- |
| `cmd/tempura` | Reads flags and environment variables, loads the configuration, wires the components, and starts the server |
| `internal/server` | HTTP endpoints. Limits request bodies to 1 MB and returns errors as JSON |
| `internal/handler` | Parses audit log entries, and provisions and revokes grants |
| `internal/pam` | Grant types and the PAM API client that reads a grant's current state |
| `internal/mapper` | Matches a grant to an entitlement, extracts captures and vars, evaluates conditions, and resolves templates |
| `internal/provider` | Installs provider plugins and talks to them over gRPC |
| `internal/store` | Saves and loads grant state |
| `internal/config` | Loads and validates the YAML file, and expands environment variables and secrets |

### HTTP endpoints

| Endpoint | Method | Purpose |
| --- | --- | --- |
| `/api/pubsub` | `POST` | Pub/Sub push delivery. The normal entry point |
| `/api/reconcile` | `POST` | Checks stored grants against PAM. Takes no arguments |
| `/api/grant` | `POST` | Reconciles a grant against PAM when enabled |
| `/api/revoke` | `POST` | Reconciles a grant against PAM when enabled |
| `/health` | `GET` | Liveness. Returns `200` while the process runs |
| `/ready` | `GET` | Readiness. Returns `503` until all provider plugins are installed |

`/api/grant` and `/api/revoke` require `--direct-api`. See [Direct endpoints](security.md#direct-endpoints).

### Providers

At startup, Tempura downloads each configured provider from its registry into the plugin directory. It verifies the archive's SHA-256 checksum against the registry's checksum file and, when the registry publishes one, the GPG signature of that file. If a [lock file](configuration.md#lock-file) is set, the archive must also match a hash recorded there.

API requests return `503` until installation finishes. Tempura identifies plugins by full source address and version.

A provider process starts the first time a grant needs it and is reused afterwards. If the connection to a provider fails, Tempura restarts the provider and retries once.

Tempura speaks versions 5 and 6 of the Terraform plugin protocol.

### Grant state

Each grant's state is one JSON object, named after the grant:

```
projects/<project>/locations/<location>/entitlements/<entitlement>/grants/<grant>.json
```

The Cloud Storage store creates the object only if it does not exist and updates it only if its generation is unchanged, so two instances cannot both record the same grant.

The in-memory store exists for local development.

## Design decisions

### Call providers over gRPC, not through the Terraform CLI

Tempura speaks the provider plugin protocol directly. This avoids shipping the Terraform CLI in the image, parsing HCL, and managing Terraform state. A grant maps to a short list of resources with one lifecycle: created when the grant starts, removed when it ends. Tempura records only the IDs and attributes it needs to remove them.

### Store state in Cloud Storage, not a database

Cloud Storage generation preconditions protect each checkpoint and cleanup from stale workers.

### Receive events by Pub/Sub push

Cloud Run can scale to zero between events and scheduled checks. Pub/Sub retries failed deliveries and can route messages that keep failing to a dead-letter topic.
