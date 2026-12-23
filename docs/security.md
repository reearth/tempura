# Security guide

## Security model

Tempura gives nobody standing access to an external product. It rests on three rules:

1. **Access is time-bound.** Tempura creates access only for an active PAM grant, and every PAM grant has a duration. No configuration option creates access that outlives its grant.
2. **Revocation is automatic.** When a grant ends, PAM emits an event and Tempura removes the resources it created. Nobody has to remember.
3. **Users never hold credentials.** Provider credentials stay in Secret Manager. Users interact only with PAM.

## Trust boundaries

Approval and execution belong to different systems.

| Responsibility | Owner |
| --- | --- |
| Who can request, who approves, maximum duration | Google Cloud PAM |
| Verifying the requester's identity | Google Cloud IAM |
| Audit log of requests and approvals | Cloud Audit Logs |
| Storing provider credentials | Secret Manager |
| Creating and deleting access in external products | Tempura |

Tempura cannot approve a grant, extend its duration, or change a PAM policy.

### Events are not trusted

A Pub/Sub message only tells Tempura which grant to look at. Before acting, Tempura reads that grant from the PAM API and uses the state, requester, and justification that PAM returns. A forged or replayed message cannot provision a grant that PAM has not approved, and cannot keep alive one that has ended.

### Direct endpoints

Both direct endpoints are disabled by default. With `--direct-api`, either endpoint reconciles the named grant against PAM. The caller cannot choose the outcome.

### If Tempura is compromised

An attacker who controls the Tempura service account can read every provider credential and use it directly. The damage is bounded by what those credentials can do in each product, so scope them narrowly. The attacker cannot change PAM policies, approve grants, or change Google Cloud IAM, unless you grant the service account more than this guide recommends.

## Revocation guarantees

A failed grant gets noticed, because the user asks again. A failed revocation does not. Tempura protects revocation in several ways:

- **Scheduled checks.** [Cloud Scheduler](deployment.md#10-schedule-reconciliation) calls `/api/reconcile` through Cloud Run IAM. The caller cannot select grants or provide state.
- **Delivery is retried.** Pub/Sub redelivers an event until Tempura acknowledges it. If Tempura is down or scaled to zero, the event waits.
- **Repeats are harmless.** Revoking a resource that is already gone succeeds.
- **Missing state.** Recovery requires PAM to confirm prior activation and the requester. A conflicting grant puts recovery on hold for manual review.
- **Deletion is the default.** `on_revoke` deletes the resource unless you configure an update.
- **Partial grants are rolled back.** If provisioning fails partway, or the state cannot be saved, Tempura removes what it created.

These guarantees have limits:

- Pub/Sub stops retrying when the subscription's message retention ends (7 days by default). Attach a dead-letter topic and alert on it.
- The state-loss fallback works only for resources that define a `resource_id`, and only if the template needs no context data. See [Revoking without state](configuration.md#revoking-without-state-resource_id).
- The log sink must include every PAM method listed in the [deployment guide](deployment.md#5-route-pam-events-to-pubsub). A sink without `PAMEndGrant` never delivers expirations.

## Threats and mitigations

| Threat | Mitigation |
| --- | --- |
| Forged or replayed Pub/Sub message | Tempura reads the grant from PAM before acting. Cloud Run requires an authenticated caller |
| Call to `/api/grant` or `/api/revoke` | Leave direct endpoints disabled |
| Leaked provider credential | Keep credentials in Secret Manager. Keep `LOG_LEVEL` at `info` or higher |
| Compromised Tempura service account | Grant only the roles in the deployment guide. Scope provider credentials narrowly |
| Tampered or deleted grant state | Restrict the bucket to the service account. Enable object versioning. Define `resource_id` |
| Entitlement pattern that matches too much | Anchor every `id` with `^` and `$`. Keep capture groups narrow |
| Requester names someone else's account in the justification | Derive the identity from the requester's email where possible. Otherwise approvers must check it |
| Tampered provider plugin | Use a [lock file](configuration.md#lock-file), so that Tempura runs only plugins whose hashes you have reviewed |

## Hardening

### Authentication

- Deploy Cloud Run with `--no-allow-unauthenticated`.
- Create the push subscription with `--push-auth-service-account`.
- Grant `roles/run.invoker` on the service to that account only.

The [deployment guide](deployment.md) has the commands.

### Service account

Grant the Tempura service account only the roles listed under [IAM roles](deployment.md#iam-roles), each on the narrowest resource: individual secrets, the state bucket, and the service itself. Do not grant project-wide admin roles or roles that can change IAM policies.

### Provider credentials

- Refer to credentials with `${secret:...}`. Do not put them in the configuration file or in plain environment variables.
- Give each credential the smallest scope the provider allows. For example, use a MongoDB Atlas service account limited to one project, or a GitHub fine-grained token limited to the permissions the resources need.
- Choose how rotation takes effect. A `latest` reference picks up a new secret version on the next cold start. A pinned version changes only when you edit the configuration.
- Use regional secrets when the data must stay in one location.

### Provider plugins

A provider plugin runs with the provider's credentials, so treat it as part of your trusted code.

Without a lock file, Tempura checks each download against checksums that the registry itself supplies. This detects a corrupted download, not a registry or release that has been tampered with.

With a [lock file](configuration.md#lock-file), the versions and hashes are in your repository. A plugin changes only when a reviewed commit changes the lock file, and Tempura exits if a download does not match.

### Logging

Keep `LOG_LEVEL` at `info` or higher in production. `debug` and `trace` log data returned by providers, which can include sensitive values.

### State bucket

```bash
gcloud storage buckets update gs://${PROJECT_ID}-tempura-state \
  --uniform-bucket-level-access \
  --versioning
```

Grant access to the bucket only to the Tempura service account. Versioning keeps earlier copies of the state, so you can recover an object that was overwritten or deleted.

Tempura creates a state object only if it does not exist, and updates it only if it has not changed, so two instances cannot both record the same grant. A ten-minute lease bounds recovery after a worker stops. A provider write interrupted before its ID is saved may require manual recovery.

### Entitlement patterns

An `id` matches anywhere in the entitlement ID unless it is anchored.

```yaml
# Matches only "storage-admin".
- id: "^storage-admin$"

# Also matches "storage-admin-prod" and "my-storage-admin".
- id: "storage-admin"

# Accepts only lowercase letters and hyphens as the role.
- id: "^mongodb-(?P<role>[a-z-]+)$"

# Accepts anything as the role.
- id: "^mongodb-(?P<role>.+)$"
```

Use `conditions` to restrict an entitlement to specific projects, locations, or requesters:

```yaml
- id: "^admin-access$"
  conditions:
    project:
      in: [prod-project-a, prod-project-b]
    requester:
      regex: "^[^@]+@example\\.com$"
```

## Audit trail

Every step of a grant is recorded in Google Cloud:

| Source | What it records |
| --- | --- |
| PAM, in Cloud Audit Logs | Who requested, who approved, which entitlement, for how long, and when the grant ended |
| Tempura, in Cloud Logging | Which resources it created and removed, with which provider, and whether it succeeded |
| Cloud Storage | Each version of the grant state, if versioning is on |
| Secret Manager | Each read of a credential, if Data Access audit logs are on |

The grant ID appears in the PAM entries and in the Tempura entries, so one query follows a grant from request to removal.

PAM writes its audit logs without any setup. Data Access audit logs for Secret Manager and Cloud Storage are off by default; [enable them](https://cloud.google.com/logging/docs/audit/configure-data-access) if you need a record of every read.

## Compliance

Tempura is not certified against any framework. It can supply evidence for controls such as these:

| Framework | Controls | Evidence Tempura helps provide |
| --- | --- | --- |
| SOC 2 | CC6.1, CC6.3 | Access is approved, time-bound, and removed automatically. PAM logs show who approved what |
| ISO/IEC 27001:2013 | A.9.2.2, A.9.2.6 | Access is provisioned on approval and removed when the grant ends |
| PCI DSS | Requirement 7 | Access to in-scope systems is granted by need and expires |
| GDPR | Articles 25 and 32 | Access to personal data lasts only as long as it is needed |
