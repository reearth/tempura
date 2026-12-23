# Configuration reference

Tempura reads one YAML file. Set its path with `--config` or `TEMPURA_CONFIG` (default: `config.yaml`).

The file has three top-level keys:

| Key | Purpose |
| --- | --- |
| [`providers`](#providers) | Terraform providers and their credentials |
| [`entitlements`](#entitlements) | Which PAM entitlements create which resources |
| [`store`](#store) | Where Tempura records what it created |

## Minimal example

When a user's `mongodbatlas-project-owner` grant becomes active, Tempura makes them an owner of the project. When the grant ends, Tempura removes the assignment.

```yaml
providers:
  - name: mongodbatlas
    source: mongodb/mongodbatlas
    version: "2.12.0"
    config:
      client_id: ${MONGODB_ATLAS_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/mongodb-atlas-client-secret/versions/latest}

entitlements:
  - id: "^mongodbatlas-project-owner$"
    resources:
      - type: mongodbatlas_cloud_user_project_assignment
        provider: mongodbatlas
        config:
          project_id: "<project-id>"
          username: "{{.Grant.Requester}}"
          roles:
            - GROUP_OWNER
        resource_id: "{{.ResourceConfig.project_id}}/{{.Grant.Requester}}"

store:
  type: gcs
  gcs:
    bucket: my-project-tempura-state
```

For more examples, see the per-product pages in [`setup/`](setup/).

## Providers

Each entry is one Terraform provider. Tempura downloads the plugin at startup and passes `config` to it.

| Field | Required | Description |
| --- | --- | --- |
| `name` | Yes | Name that resources use to refer to this provider |
| `source` | Yes | Registry address, for example `mongodb/mongodbatlas` |
| `version` | Yes, unless you use a [lock file](#lock-file) | Exact provider version to install, for example `2.12.0` |
| `alias` | No | Second name, for several configurations of one provider |
| `config` | No | Provider arguments, as in a Terraform `provider` block |

### Aliases

To configure the same provider more than once, give each entry an `alias`. Resources refer to it as `<name>.<alias>`, for example `mongodbatlas.prod`.

```yaml
providers:
  - name: mongodbatlas
    alias: dev
    source: mongodb/mongodbatlas
    version: "2.12.0"
    config:
      client_id: ${DEV_ATLAS_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/dev-atlas-client-secret/versions/latest}

  - name: mongodbatlas
    alias: prod
    source: mongodb/mongodbatlas
    version: "2.12.0"
    config:
      client_id: ${PROD_ATLAS_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/prod-atlas-client-secret/versions/latest}
```

### Lock file

Tempura can verify provider plugins against a [Terraform dependency lock file](https://developer.hashicorp.com/terraform/language/files/dependency-lock) (`.terraform.lock.hcl`). Set its path with `--lock-file` or `TEMPURA_LOCK_FILE`.

With a lock file:

- Tempura installs the version that the lock file records. `version` in the configuration becomes optional. If you set it, it is a constraint that the locked version must satisfy, for example `~> 2.12`.
- Every downloaded plugin archive must match a `zh:` or `h1:` hash in the lock file. Tempura exits instead of running a plugin that does not match.
- Every configured provider must be in the lock file.
- Tempura discards plugins that are already in the plugin directory and downloads them again. A binary on disk cannot be checked against the archive hashes.

Tempura reads the lock file and never changes it. Create it with Terraform:

1. Declare the providers from your configuration in a Terraform file, for example `versions.tf`:

   ```hcl
   terraform {
     required_providers {
       mongodbatlas = {
         source  = "mongodb/mongodbatlas"
         version = "2.12.0"
       }
     }
   }
   ```

2. Record the hashes for the platform that Tempura runs on:

   ```bash
   terraform providers lock -platform=linux_amd64
   ```

3. Commit `.terraform.lock.hcl` and deploy it with the configuration.

To upgrade a provider, change the version in the Terraform file, run `terraform init -upgrade`, and run the `terraform providers lock` command again. Tools that update Terraform lock files, such as Dependabot and Renovate, can open these changes for you.

## Entitlements

Each entry maps PAM entitlements to the resources Tempura creates for them.

| Field | Required | Description |
| --- | --- | --- |
| `id` | Yes | Regular expression matched against the PAM entitlement ID |
| `conditions` | No | Extra rules the grant must satisfy |
| `vars` | No | Values extracted from grant fields |
| `resources` | Yes | Resources to create. At least one |

Entitlements are evaluated in order. Tempura uses the first entry whose `id` and `conditions` both match, so put specific entries before general ones.

### Matching by ID

`id` is a [Go regular expression](https://pkg.go.dev/regexp/syntax). It matches anywhere in the entitlement ID unless you anchor it, so always write `^...$`.

```yaml
entitlements:
  # Matches only "storage-admin".
  - id: "^storage-admin$"

  # Without anchors, this also matches "storage-admin-prod".
  - id: "storage-admin"
```

Named capture groups become template variables. This entry matches `datadog-team-platform-admin` and sets `{{.Captures.team}}` to `platform`:

```yaml
entitlements:
  - id: "^datadog-team-(?P<team>[a-z0-9-]+)-admin$"
```

Keep captures narrow. `[a-z0-9-]+` accepts only what an entitlement ID can contain; `.+` accepts anything.

### Conditions

`conditions` restricts an entry by grant fields. Every condition must hold.

```yaml
entitlements:
  - id: "^admin-access$"
    conditions:
      project:
        equals: prod-project
      location:
        in: [us-central1, us-east1]
      requester:
        regex: "^[^@]+@example\\.com$"
```

Fields: `project`, `location`, `requester`, `approver`, `justification`, `entitlement_id`, `grant_id`, `status`.

Set exactly one non-empty operator per field. Unknown fields and empty lists prevent startup.

| Operator | Matches when the field |
| --- | --- |
| `equals` | Equals the value |
| `not_equals` | Differs from the value |
| `regex` | Matches the regular expression |
| `in` | Is one of the listed values |
| `not_in` | Is none of the listed values |

### Vars (identity mapping)

Use `vars` when the external product does not identify users by their Google email. Each var applies a regular expression to one grant field and exposes the `value` capture group as `{{.Vars.<name>}}`.

| Field | Required | Description |
| --- | --- | --- |
| `pattern` | Yes | Regular expression with a capture group named `value` |
| `source` | No | Grant field to read: `justification` (default), `requester`, `approver`, `project`, or `location` |
| `required` | No | If `true`, the grant fails when the pattern does not match. Default: `false` |

To derive the identifier from the requester's email, read `requester`. This sets `{{.Vars.login}}` to `octocat` for `octocat@example.com`:

```yaml
vars:
  login:
    pattern: "^(?P<value>[^@]+)@"
    source: requester
    required: true
```

To let the requester supply the identifier, read the justification. The requester writes, for example, `Need access to the platform repos. login:octocat`:

```yaml
vars:
  login:
    pattern: "login:(?P<value>[a-zA-Z0-9-]+)"
    required: true
```

A requester can name any account in the justification. Approvers must check that it belongs to the requester.

## Resources

Each resource is one Terraform resource that Tempura creates when the grant becomes active and removes when the grant ends.

| Field | Required | Description |
| --- | --- | --- |
| `type` | Yes | Terraform resource type, for example `github_team_membership` |
| `provider` | Yes | Provider `name`, or `<name>.<alias>` |
| `config` | No | Resource arguments. Values can use [templates](#templates) |
| `contexts` | No | Data sources to read before the resource is created |
| `id` | No | Name that other resources in the entitlement use to refer to this one |
| `resource_id` | No | Template for the provider's import ID, used to revoke when the grant state is lost |
| `on_revoke` | No | What to do when the grant ends. Default: delete the resource |

### Contexts

A context is a Terraform data source. Use one to look up a value the resource needs, such as the ID of a user. Its attributes are available as `{{.Context.<id>.<attribute>}}`.

| Field | Required | Description |
| --- | --- | --- |
| `id` | Yes | Name used in templates |
| `source` | Yes | Data source type, for example `datadog_user` |
| `config` | No | Data source arguments. Values can use templates |
| `provider` | No | Provider to use. Default: the resource's provider |

```yaml
resources:
  - type: datadog_team_membership
    provider: datadog
    contexts:
      - id: team
        source: datadog_team
        config:
          filter_keyword: "{{.Captures.team}}"
      - id: user
        source: datadog_user
        config:
          filter: "{{.Grant.Requester}}"
          exact_match: true
    config:
      team_id: "{{.Context.team.id}}"
      user_id: "{{.Context.user.id}}"
      role: admin
```

Tempura checks context dependencies at startup. A context can use another context's attributes. Tempura reads contexts in dependency order and skips any that no template refers to.

### References between resources

Give a resource an `id` to use its attributes in a later resource as `{{.Resource.<id>.<attribute>}}`. Tempura creates resources in dependency order.

This example invites the requester to an organization and then adds them to a team:

```yaml
resources:
  - id: member
    type: mongodbatlas_cloud_user_org_assignment
    provider: mongodbatlas
    config:
      org_id: "<org-id>"
      username: "{{.Grant.Requester}}"
      roles:
        org_roles:
          - ORG_MEMBER

  - type: mongodbatlas_cloud_user_team_assignment
    provider: mongodbatlas
    config:
      org_id: "<org-id>"
      team_id: "<team-id>"
      user_id: "{{.Resource.member.user_id}}"
```

If a resource fails to create, Tempura removes the resources it already created for that grant.

### Revoking without state: `resource_id`

Tempura uses saved state first. If it is missing, Tempura resolves `resource_id` only when PAM confirms prior activation and the requester. If another grant may own the resource, Tempura records `review` and logs an error. Check ownership before cleaning up manually.

```yaml
resource_id: "{{.ResourceConfig.project_id}}/{{.Grant.Requester}}"
```

The format is the one the provider documents for `terraform import`. Set `resource_id` whenever you can: without it, a resource whose state is lost stays in place and Tempura only logs a warning.

Context and resource data are not available during this fallback. A `resource_id` that uses `{{.Context...}}` or `{{.Resource...}}`, or a `{{.ResourceConfig...}}` value built from them, cannot be resolved.

### `on_revoke`

By default, Tempura deletes the resource when the grant ends. To change the resource instead, set `action: update` and give the arguments to apply:

```yaml
on_revoke:
  action: update
  update_config:
    email: "{{.Grant.Requester}}"
    disabled: true
```

Prefer the default. A deleted resource leaves no access behind; an updated one keeps whatever `update_config` does not change.

## Templates

String values in `config`, context `config`, `update_config`, and `resource_id` are [Go templates](https://pkg.go.dev/text/template).

| Variable | Value |
| --- | --- |
| `{{.Grant.Requester}}` | Requester's email |
| `{{.Grant.Approver}}` | Approver's email |
| `{{.Grant.Justification}}` | Justification text |
| `{{.Grant.GrantID}}` | PAM grant ID |
| `{{.Grant.EntitlementID}}` | PAM entitlement ID |
| `{{.Grant.Project}}` | Project ID or number, `folders/<number>` or `organizations/<number>` |
| `{{.Grant.Location}}` | Google Cloud location |
| `{{.Captures.<name>}}` | Named capture group from the entitlement `id` |
| `{{.Vars.<name>}}` | Value extracted by `vars` |
| `{{.Context.<id>.<attribute>}}` | Attribute of a context |
| `{{.Resource.<id>.<attribute>}}` | Attribute of an earlier resource |
| `{{.ResourceConfig.<argument>}}` | Argument from the resource's `config`. `resource_id` only |

No template functions are available beyond the Go built-ins. To transform a value, use `vars`.

A reference to a capture, var, context, or resource that does not exist fails the grant.

## Environment variables and secrets

Tempura expands references in the file before it parses the YAML, so they work in any value.

| Syntax | Replaced with |
| --- | --- |
| `${VAR}` or `$VAR` | The environment variable `VAR` |
| `${secret:projects/<project>/secrets/<name>/versions/<version>}` | A Secret Manager secret |
| `${secret:projects/<project>/locations/<location>/secrets/<name>/versions/<version>}` | A regional Secret Manager secret |

A reference to an environment variable that is not set is left as written. This keeps literal values such as MongoDB Atlas `auth_database_name: "$external"` intact.

Environment variables are expanded first, so a secret path can contain them:

```yaml
config:
  token: ${secret:projects/${GCP_PROJECT}/secrets/github-token/versions/latest}
```

The service account that runs Tempura needs `secretmanager.versions.access` on each secret.

## Store

The store records the resources Tempura created for each grant, so that it can remove them when the grant ends.

| Field | Description |
| --- | --- |
| `type` | `memory` (default) or `gcs` |
| `gcs.bucket` | Cloud Storage bucket. Required when `type` is `gcs` |
| `gcs.prefix` | Object name prefix. Optional |

```yaml
store:
  type: gcs
  gcs:
    bucket: my-project-tempura-state
    prefix: grants
```

`memory` loses its contents when the process stops. Use it only for local development: on Cloud Run, an instance that restarts forgets what it created.
