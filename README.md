<p align="center">
  <a href="https://github.com/reearth/tempura">
    <img src="docs/icon.png" alt="Tempura Logo" width="240"/>
  </a>
  <h2 align="center">Tempura</h2>
  <p align="center">One front door for privileged access, from Google Cloud to every SaaS you depend on.<br/>Built on <a href="https://docs.cloud.google.com/iam/docs/pam-overview">Google Cloud Privileged Access Manager (PAM)</a></p>
</p>

<p align="center">
  <a href="https://github.com/reearth/tempura/actions/workflows/ci.yaml"><img src="https://github.com/reearth/tempura/actions/workflows/ci.yaml/badge.svg?branch=main" alt="CI"/></a>
  <a href="https://github.com/reearth/tempura/releases"><img src="https://img.shields.io/github/v/release/reearth/tempura" alt="Latest release"/></a>
  <a href="https://hub.docker.com/r/reearth/tempura"><img src="https://img.shields.io/docker/v/reearth/tempura?label=docker&sort=semver" alt="Docker image"/></a>
  <a href="./LICENSE"><img src="https://img.shields.io/badge/license-Apache--2.0-blue.svg" alt="License: Apache 2.0"/></a>
</p>

<p align="center">
  Nobody holds standing access. Every grant is approved by a person. Every grant expires.
</p>

## Overview

<p align="center">
  <img src="docs/banner.jpg" alt="Overview"/>
</p>

**Tempura** extends Google Cloud PAM to any product that has a [Terraform provider](https://registry.terraform.io/browse/providers): GitHub, MongoDB Atlas, Datadog, Cloudflare, Auth0, Vault, and thousands more. Requesting access to a SaaS product works exactly like requesting a Google Cloud role: one console, one approval flow, one audit trail, and access that always expires.

A person still approves every request. Tempura automates what comes after the approval: creating the access and, more importantly, removing it.

It is one container on Cloud Run and a few dozen lines of YAML. There is no database, no Terraform CLI, and no state file. It can scale to zero between grant events and scheduled checks.

## Why

Google Cloud PAM already keeps access to Google Cloud in good shape: nobody holds standing roles, every request is approved, and every grant expires. Outside Google Cloud, a request is usually a Slack message, granted by hand in a different console for each product. Every product has its own front door.

Tempura puts every product behind the one you already have.

| | Separate front doors | Through PAM with Tempura |
| --- | --- | --- |
| **Requesting** | A Slack message, with no menu of what you can ask for | The PAM request screen, for every product |
| **Removing** | By hand, when an audit finds it months later | Automatic, the moment the grant ends |
| **Auditing** | Slack threads and one admin console per product | Cloud Audit Logs |

Because every grant expires, permanent permissions never accumulate. There is nothing left over for a periodic access review to find.

## How it works

```
PAM grant activated / ended → Cloud Audit Logs → Pub/Sub → Cloud Run (Tempura) → Terraform provider → External API
```

When a grant becomes active, Tempura asks the provider to create a resource. When the grant expires, is revoked, or is withdrawn, it asks the provider to delete it.

Approval and execution are handled by different systems. Tempura owns only the last row.

| Responsibility | Owner |
| --- | --- |
| Who can request, who approves, maximum duration | Google Cloud PAM |
| Verifying the requester's identity | Google Cloud IAM |
| Audit log | Cloud Audit Logs |
| Storing credentials for external products | Secret Manager |
| Creating and deleting access in external products | **Tempura** |

Tempura cannot approve a grant, extend a duration, or change a PAM policy. It only acts on grants that PAM has already approved, within the scope of that approval.

It talks to Terraform providers directly, over the gRPC plugin protocol the Terraform CLI uses. Supporting a new product means picking a mature provider your team already knows, not building and maintaining an integration.

> See [Architecture](docs/architecture.md) for the system design and data flow.

## Usage

**Users** request SaaS access the same way as a Google Cloud role: pick an entitlement in PAM (for example `mongodbatlas-read`), choose a duration, write a justification, and wait for approval. The access disappears when the time is up. Users never receive a credential. Provider credentials stay in Secret Manager, and where the product supports it, the access is tied to the requester's Google identity.

**Approvers** review the request in the same screen, with the same notification, as any other PAM request. Tempura only runs after that approval.

**Administrators** add a new kind of access with a pull request. This is the entire definition for read-only access to a MongoDB Atlas project:

```yaml
providers:
  - name: mongodbatlas
    source: mongodb/mongodbatlas
    version: "2.12.0"
    config:
      client_id: ${MONGODB_ATLAS_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/mongodb-atlas-client-secret/versions/latest}

entitlements:
  - id: "^mongodbatlas-read$"
    resources:
      - type: mongodbatlas_database_user
        provider: mongodbatlas
        contexts:
          - id: project
            source: mongodbatlas_project
            config:
              name: my-project
        config:
          username: "<workforce-idp-id>/google-apps|{{.Grant.Requester}}"
          project_id: "{{.Context.project.project_id}}"
          auth_database_name: "$external"
          oidc_auth_type: USER
          roles:
            - role_name: readAnyDatabase
              database_name: admin
```

- The credential is a Secret Manager reference. It is never written in the file or shown to a user.
- `id` is a regular expression. Anchor it with `^` and `$` so a typo cannot match a broader set of entitlements.
- `{{.Grant.Requester}}` is the requester's email from the PAM grant. Nothing in the file is specific to one person.
- `on_revoke` defaults to `delete`. When the grant ends, the database user is removed, not demoted.

> Examples per product: [GitHub](docs/setup/github.md), [MongoDB Atlas](docs/setup/mongodbatlas.md), [Datadog](docs/setup/datadog.md), [Cloudflare](docs/setup/cloudflare.md), [Auth0](docs/setup/auth0.md), [Grafana](docs/setup/grafana.md), [Vault](docs/setup/vault.md), [Google Cloud](docs/setup/google.md).
> All options are in the [configuration reference](docs/configuration.md).

## Security

**No standing privileges, by structure.** When a grant ends, the resource is deleted by default, not downgraded, and no configuration option creates access without an expiry. Every grant that exists was approved recently, by a named person, for a stated reason. The same model fits AI agents: a scoped grant obtained when the task needs it and gone when the task is done.

**Revocation survives failures.** A failed grant gets noticed, because the user asks again. A failed revocation does not, so it has several layers of protection:

- **Retries.** Pub/Sub redelivers an event until Tempura acknowledges it. Downtime or a bad deploy does not lose it.
- **Safe to repeat.** Processing the same event twice is harmless.
- **Recovers missing state.** Tempura can rebuild an import ID from `resource_id` after checking PAM activation history and other grants.
- **Rollback.** If one of several resources in a grant fails to create, the ones already created are rolled back and the event is retried.
- **Visible failures.** Events that cannot be processed can go to a dead-letter queue and raise an alert.

**One audit trail.** The request, the approval, the resource Tempura created, and its deletion are all in Cloud Logging, linked by the grant ID. The retention, sinks, alerting, and SIEM forwarding you already run for Google Cloud cover SaaS access too.

> See the [Security guide](docs/security.md) for the trust model, threat model, and IAM recommendations.

## Get started

1. **Write your config.** Map PAM entitlements to external resources ([configuration reference](docs/configuration.md)).
2. **Deploy to Cloud Run.** Use the [`reearth/tempura`](https://hub.docker.com/r/reearth/tempura) image. It is a single container, about 15 minutes end to end ([deployment guide](docs/deployment.md)).
3. **Request access in PAM.** Users request access as usual. Tempura handles the rest.

## FAQ

**Does Tempura require the Terraform CLI or Terraform Cloud?**
No. It talks to Terraform providers directly over gRPC and keeps no Terraform state.

**Can one entitlement create multiple resources?**
Yes. Resources can reference each other with `{{.Resource.<id>.<field>}}` templates.

**Does this work outside Google Cloud?**
Tempura requires Google Cloud PAM for approval, identity, and audit. The products it provisions can be anywhere.

**What if usernames differ from Google emails?**
Use [vars](docs/configuration.md#vars-identity-mapping) to extract the identifier from the requester's email or the grant justification.

**What is not covered yet?**
Products that offer only static credentials. Service accounts, AI agents, and other non-human identities still receive permissions through Terraform rather than through PAM.

## Why "Tempura"? 🍤

The name blends *temporary* and *access*, after the Japanese dish of seafood and vegetables fried in a light, crispy batter. It is best served fresh and never meant to sit around. Neither is access: each grant is made to order, served for the time it was requested, and cleared away when that time is up.

## License

Tempura is released under the Apache 2.0 License. See [LICENSE](./LICENSE) for details.

The code in `internal/gen` is generated from HashiCorp's [Terraform plugin protocol](https://github.com/hashicorp/terraform-plugin-go) definitions and is licensed under the [Mozilla Public License 2.0](https://www.mozilla.org/en-US/MPL/2.0/).

The logo is based on the Go gopher, designed by [Renee French](https://reneefrench.blogspot.com/) and licensed under [CC BY 4.0](https://creativecommons.org/licenses/by/4.0/).
