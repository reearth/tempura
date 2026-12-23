# Auth0

Examples for the [Auth0 provider](https://registry.terraform.io/providers/auth0/auth0/latest).

## Provider

```yaml
providers:
  - name: auth0
    source: auth0/auth0
    version: "1.36.0"
    config:
      domain: ${AUTH0_DOMAIN}
      client_id: ${AUTH0_CLIENT_ID}
      client_secret: ${secret:projects/my-project/secrets/auth0-client-secret/versions/latest}
```

## Entitlements

### Tenant role

`auth0-admin` assigns the `admin` role to the requester.

```yaml
entitlements:
  - id: "^auth0-admin$"
    resources:
      - type: auth0_user_role
        provider: auth0
        contexts:
          - id: role
            source: auth0_role
            config:
              name: admin
          - id: user
            source: auth0_user
            config:
              query: 'email:"{{.Grant.Requester}}"'
        config:
          user_id: "{{.Context.user.user_id}}"
          role_id: "{{.Context.role.id}}"
```

### Organization role

`auth0-org-admin` assigns the `admin` role to the requester within the `my-org` organization.

```yaml
entitlements:
  - id: "^auth0-org-admin$"
    resources:
      - type: auth0_organization_member_role
        provider: auth0
        contexts:
          - id: org
            source: auth0_organization
            config:
              name: my-org
          - id: role
            source: auth0_role
            config:
              name: admin
          - id: user
            source: auth0_user
            config:
              query: 'email:"{{.Grant.Requester}}"'
        config:
          organization_id: "{{.Context.org.id}}"
          user_id: "{{.Context.user.user_id}}"
          role_id: "{{.Context.role.id}}"
```

### API permission

`auth0-api-project-reader` grants the `read:projects` permission on an API.

```yaml
entitlements:
  - id: "^auth0-api-project-reader$"
    resources:
      - type: auth0_user_permission
        provider: auth0
        contexts:
          - id: user
            source: auth0_user
            config:
              query: 'email:"{{.Grant.Requester}}"'
        config:
          user_id: "{{.Context.user.user_id}}"
          resource_server_identifier: https://api.example.com
          permission: read:projects
```
