# Google Cloud

Examples for the [Google Cloud provider](https://registry.terraform.io/providers/hashicorp/google/latest).

> [!NOTE]
> Google Cloud PAM manages Google Cloud IAM roles natively, so you do not need Tempura for them. These examples are for reference only.

## Provider

```yaml
providers:
  - name: google
    source: hashicorp/google
    version: "7.12.0"
```

## Entitlements

### Project role

`google-cloud-run-developer` grants `roles/run.developer` on a project.

```yaml
entitlements:
  - id: "^google-cloud-run-developer$"
    resources:
      - type: google_project_iam_member
        provider: google
        config:
          project: my-project
          role: roles/run.developer
          member: "user:{{.Grant.Requester}}"
        resource_id: "{{.ResourceConfig.project}} {{.ResourceConfig.role}} {{.ResourceConfig.member}}"
```

### Bucket role

`google-storage-object-admin` grants `roles/storage.objectAdmin` on one Cloud Storage bucket.

```yaml
entitlements:
  - id: "^google-storage-object-admin$"
    resources:
      - type: google_storage_bucket_iam_member
        provider: google
        config:
          bucket: my-bucket
          role: roles/storage.objectAdmin
          member: "user:{{.Grant.Requester}}"
        resource_id: "{{.ResourceConfig.bucket}} {{.ResourceConfig.role}} {{.ResourceConfig.member}}"
```
