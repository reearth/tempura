# Cloudflare

Examples for the [Cloudflare provider](https://registry.terraform.io/providers/cloudflare/cloudflare/latest).

## Provider

```yaml
providers:
  - name: cloudflare
    source: cloudflare/cloudflare
    version: "5.14.0"
    config:
      api_token: ${secret:projects/my-project/secrets/cloudflare-token/versions/latest}
```

## Entitlements

### Account member

`cloudflare-account-member` adds the requester to an account with the given roles.

```yaml
entitlements:
  - id: "^cloudflare-account-member$"
    resources:
      - type: cloudflare_account_member
        provider: cloudflare
        config:
          account_id: "<account-id>"
          email: "{{.Grant.Requester}}"
          roles:
            - "<role-id>"
```
