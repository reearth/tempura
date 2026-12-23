# MongoDB Atlas

Examples for the [MongoDB Atlas provider](https://registry.terraform.io/providers/mongodb/mongodbatlas/latest).

## Provider

```yaml
providers:
  - name: mongodbatlas
    source: mongodb/mongodbatlas
    version: "2.12.0"
    config:
      client_id: ${MONGODB_ATLAS_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/mongodb-atlas-client-secret/versions/latest}
```

## Entitlements

### Database user

`mongodbatlas-read` creates a read-only database user tied to the requester's Google identity through [workforce identity federation](https://www.mongodb.com/docs/atlas/workforce-oidc/), so there is no password to hand over.

`$external` is kept as written because no environment variable has that name.

```yaml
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

### Project role

`mongodbatlas-project-owner` makes the requester an owner of a project.

```yaml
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
```

### Organization role

`mongodbatlas-org-owner` makes the requester an owner of the organization.

```yaml
entitlements:
  - id: "^mongodbatlas-org-owner$"
    resources:
      - type: mongodbatlas_cloud_user_org_assignment
        provider: mongodbatlas
        config:
          org_id: "<org-id>"
          username: "{{.Grant.Requester}}"
          roles:
            org_roles:
              - ORG_OWNER
        resource_id: "{{.ResourceConfig.org_id}}/{{.Grant.Requester}}"
```

### Team membership

`mongodbatlas-team-platform` adds the requester to a team. The requester must already belong to the organization.

```yaml
entitlements:
  - id: "^mongodbatlas-team-platform$"
    resources:
      - type: mongodbatlas_cloud_user_team_assignment
        provider: mongodbatlas
        contexts:
          - id: user
            source: mongodbatlas_cloud_user_org_assignment
            config:
              org_id: "<org-id>"
              username: "{{.Grant.Requester}}"
        config:
          org_id: "<org-id>"
          team_id: "<team-id>"
          user_id: "{{.Context.user.user_id}}"
        resource_id: "{{.ResourceConfig.org_id}}/{{.ResourceConfig.team_id}}/{{.Grant.Requester}}"
```
