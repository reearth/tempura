# HashiCorp Vault

Examples for the [Vault provider](https://registry.terraform.io/providers/hashicorp/vault/latest).

## Provider

```yaml
providers:
  - name: vault
    source: hashicorp/vault
    version: "4.5.0"
    config:
      address: ${VAULT_ADDR}
      token: ${secret:projects/my-project/secrets/vault-token/versions/latest}
```

## Entitlements

### Policy attachment

`vault-policy-secrets-admin` attaches the `secrets-admin` policy to the requester's identity entity. The entity name is the local part of the requester's email.

With `exclusive: false`, only this policy is removed when the grant ends; the entity's other policies are untouched.

```yaml
entitlements:
  - id: "^vault-policy-(?P<policy>[a-z0-9-]+)$"
    vars:
      entity:
        pattern: "^(?P<value>[^@]+)@"
        source: requester
        required: true
    resources:
      - type: vault_identity_entity_policies
        provider: vault
        contexts:
          - id: entity
            source: vault_identity_entity
            config:
              entity_name: "{{.Vars.entity}}"
        config:
          entity_id: "{{.Context.entity.id}}"
          policies:
            - "{{.Captures.policy}}"
          exclusive: false
```
