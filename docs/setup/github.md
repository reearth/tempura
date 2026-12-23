# GitHub

Examples for the [GitHub provider](https://registry.terraform.io/providers/integrations/github/latest).

GitHub identifies users by login, not email. These examples take the login from the local part of the requester's email (`octocat@example.com` becomes `octocat`). If your logins differ, read the login from the justification instead: see [Identity Mapping](../configuration.md#vars-identity-mapping).

## Provider

```yaml
providers:
  - name: github
    source: integrations/github
    version: "6.9.0"
    config:
      owner: my-organization
      token: ${secret:projects/my-project/secrets/github-token/versions/latest}
```

## Entitlements

### Repository collaborator

`github-repo-api-push` grants `push` on the `api` repository.

```yaml
entitlements:
  - id: "^github-repo-(?P<repo>[a-z0-9-]+)-(?P<permission>pull|triage|push|maintain|admin)$"
    vars:
      login:
        pattern: "^(?P<value>[^@]+)@"
        source: requester
        required: true
    resources:
      - type: github_repository_collaborator
        provider: github
        config:
          repository: "{{.Captures.repo}}"
          username: "{{.Vars.login}}"
          permission: "{{.Captures.permission}}"
        resource_id: "{{.Captures.repo}}:{{.Vars.login}}"
```

### Team membership

`github-team-platform-maintainer` adds the requester to the `platform` team as a maintainer.

```yaml
entitlements:
  - id: "^github-team-(?P<team>[a-z0-9-]+)-(?P<role>member|maintainer)$"
    vars:
      login:
        pattern: "^(?P<value>[^@]+)@"
        source: requester
        required: true
    resources:
      - type: github_team_membership
        provider: github
        config:
          team_id: "{{.Captures.team}}"
          username: "{{.Vars.login}}"
          role: "{{.Captures.role}}"
        resource_id: "{{.Captures.team}}:{{.Vars.login}}"
```

### Organization owner

`github-org-admin` makes the requester an organization owner. `downgrade_on_destroy` turns them back into a member when the grant ends, instead of removing them from the organization.

```yaml
entitlements:
  - id: "^github-org-admin$"
    vars:
      login:
        pattern: "^(?P<value>[^@]+)@"
        source: requester
        required: true
    resources:
      - type: github_membership
        provider: github
        config:
          username: "{{.Vars.login}}"
          role: admin
          downgrade_on_destroy: true
        resource_id: "my-organization:{{.Vars.login}}"
```
