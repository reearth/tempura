# Grafana

Examples for the [Grafana provider](https://registry.terraform.io/providers/grafana/grafana/latest).

The `grafana_user` data source uses Grafana's admin API, which accepts basic auth only. It does not work with service account tokens or on Grafana Cloud.

Grafana permission names are capitalized (`View`, `Edit`, `Admin`) and PAM entitlement IDs are lowercase, so define one entitlement per permission level.

## Provider

```yaml
providers:
  - name: grafana
    source: grafana/grafana
    version: "3.13.0"
    config:
      url: ${GRAFANA_URL}
      auth: ${secret:projects/my-project/secrets/grafana-basic-auth/versions/latest}
```

## Entitlements

### Folder permission

`grafana-folder-monitoring-edit` lets the requester edit the `monitoring` folder.

```yaml
entitlements:
  - id: "^grafana-folder-(?P<folder_uid>[a-z0-9-]+)-edit$"
    resources:
      - type: grafana_folder_permission_item
        provider: grafana
        contexts:
          - id: user
            source: grafana_user
            config:
              email: "{{.Grant.Requester}}"
        config:
          folder_uid: "{{.Captures.folder_uid}}"
          user: "{{.Context.user.id}}"
          permission: Edit
```

### Dashboard permission

`grafana-dashboard-app-logs-view` lets the requester view the `app-logs` dashboard.

```yaml
entitlements:
  - id: "^grafana-dashboard-(?P<dashboard_uid>[a-z0-9-]+)-view$"
    resources:
      - type: grafana_dashboard_permission_item
        provider: grafana
        contexts:
          - id: user
            source: grafana_user
            config:
              email: "{{.Grant.Requester}}"
        config:
          dashboard_uid: "{{.Captures.dashboard_uid}}"
          user: "{{.Context.user.id}}"
          permission: View
```
