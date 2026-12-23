# Tempura

Tempura extends Google Cloud PAM to external products. When a PAM grant is approved, Tempura creates access through a Terraform provider. When the grant ends, Tempura removes that access.

```
PAM grant event → Cloud Audit Logs → Pub/Sub → Cloud Run (Tempura) → Terraform provider → External API
```

Tempura reads each grant's current state from the PAM API before it acts. It does not trust the content of the Pub/Sub message.

## Documentation

| Topic | File |
| --- | --- |
| Configuration file | `docs/configuration.md` |
| System design and event flow | `docs/architecture.md` |
| Deployment | `docs/deployment.md` |
| Security model | `docs/security.md` |
| Examples per product | `docs/setup/` |

When a change alters behavior that these files describe, update them in the same change. Every complete YAML example must pass `config.Validate` and `mapper.Map`.

## Layout

```
cmd/tempura/         Entry point: flags, wiring, server start
internal/config/     YAML loading, validation, environment variable and secret expansion
internal/handler/    Audit log parsing, provisioning, revocation
internal/mapper/     Entitlement matching and template resolution
internal/pam/        Grant types and the PAM API client
internal/provider/   Plugin installation and the provider gRPC client
internal/server/     HTTP endpoints
internal/store/      Grant state: in-memory and Cloud Storage
internal/logging/    slog setup and the hclog adapter for provider plugins
internal/version/    Build version
internal/gen/        Generated gRPC code. Do not edit by hand
```

## Commands

```bash
go build ./...
go test -race ./...
make generate   # Regenerates internal/gen with buf
make lint       # Runs golangci-lint
```

CI runs the build, the tests with `-race`, the linter, `govulncheck`, and a trial release build. Pushing a `v*` tag publishes a GitHub release and the `reearth/tempura` image on Docker Hub.

## Guidelines

### Code style

- **Explain why, not what.** Do not write comments that restate the code.
- **Follow existing patterns.** When in doubt, match the surrounding code.
- **Keep it simple.** Prefer a straightforward solution to a clever one. Do not add an abstraction before it is needed.

### Testing

- **Every feature and bug fix needs a test.**
- **Use table-driven tests** when a function has several cases.
- **Name each test after the scenario** it covers.

### Security

- **Do not trust external input.** Validate it before use. This includes Pub/Sub messages, request bodies, and registry responses.
- **Apply least privilege.** Request only the permissions a task needs, and remove access as soon as its grant ends.
- **Keep secrets out of the code.** Use environment variables or Secret Manager.
- **Log security-relevant events** so that they can be traced.

### Error handling

- **Wrap errors with context:** `fmt.Errorf("load config: %w", err)`.
- **Return early** instead of nesting.
- **Do not expose internal details** in responses when a request fails.

## Configuration behavior

`docs/configuration.md` is the full reference. These rules are easy to get wrong when changing `internal/config` or `internal/mapper`:

- **Expansion order.** Environment variables (`${VAR}`, `$VAR`) are expanded first, then Secret Manager references (`${secret:...}`), then the YAML is parsed. A secret path can therefore contain an environment variable.
- **Unset variables.** A reference to an unset environment variable is left as written. This keeps literal values such as MongoDB Atlas `"$external"`.
- **Secrets.** Both global (`projects/<project>/secrets/<name>/versions/<version>`) and regional (`projects/<project>/locations/<location>/secrets/<name>/versions/<version>`) names are supported. A regional name is read from that location's endpoint.
- **Entitlement IDs.** `id` is a Go regular expression that is not anchored. The first entitlement whose `id` and `conditions` match is used.
- **Templates.** Values are Go templates with no custom functions. A reference to a missing capture, var, context, or resource is an error.
- **Revocation.** `on_revoke` defaults to `delete`. `resource_id` is used only when the grant state is missing, and it is resolved without context or resource data.
