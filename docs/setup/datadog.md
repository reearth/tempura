# Datadog

Examples for the [Datadog provider](https://registry.terraform.io/providers/DataDog/datadog/latest).

## Provider

```yaml
providers:
  - name: datadog
    source: DataDog/datadog
    version: "3.47.0"
    config:
      api_key: ${secret:projects/my-project/secrets/datadog-api-key/versions/latest}
      app_key: ${secret:projects/my-project/secrets/datadog-app-key/versions/latest}
```

## Entitlements

### Team membership

`datadog-team-engineering-admin` makes the requester an admin of the `engineering` team.

```yaml
entitlements:
  - id: "^datadog-team-(?P<team>[a-z0-9-]+)-admin$"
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

### Role

`datadog-role-admin` assigns the role matching `admin` to the requester. Only this role is removed when the grant ends; the requester's other roles are untouched.

```yaml
entitlements:
  - id: "^datadog-role-(?P<role>[a-z0-9-]+)$"
    resources:
      - type: datadog_user_role
        provider: datadog
        contexts:
          - id: role
            source: datadog_role
            config:
              filter: "{{.Captures.role}}"
          - id: user
            source: datadog_user
            config:
              filter: "{{.Grant.Requester}}"
              exact_match: true
        config:
          role_id: "{{.Context.role.id}}"
          user_id: "{{.Context.user.id}}"
```
