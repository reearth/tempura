# Deployment guide

This guide deploys Tempura to Cloud Run and connects it to PAM grant events through Pub/Sub.

## Before you begin

You need:

- A Google Cloud project with billing enabled and at least one PAM entitlement
- The `gcloud` CLI, authenticated as a user who can administer the project
- Docker, only if you build the image yourself
- A `config.yaml` (see the [configuration reference](configuration.md))

Set the variables that the commands in this guide use:

```bash
PROJECT_ID=$(gcloud config get-value project)
REGION=us-central1
PUSH_SA=tempura-push@${PROJECT_ID}.iam.gserviceaccount.com
SA=tempura@${PROJECT_ID}.iam.gserviceaccount.com
IMAGE=docker.io/reearth/tempura:latest
```

## 1. Enable the APIs

```bash
gcloud services enable \
  artifactregistry.googleapis.com \
  cloudscheduler.googleapis.com \
  logging.googleapis.com \
  privilegedaccessmanager.googleapis.com \
  pubsub.googleapis.com \
  run.googleapis.com \
  secretmanager.googleapis.com \
  storage.googleapis.com
```

## 2. Create the service account

```bash
gcloud iam service-accounts create tempura \
  --display-name="Tempura"
```

Tempura reads each grant from the PAM API before it acts on an event. Let the service account view grants:

```bash
gcloud projects add-iam-policy-binding ${PROJECT_ID} \
  --member="serviceAccount:${SA}" \
  --role="roles/privilegedaccessmanager.viewer"
```

If your entitlements are defined on a folder or an organization, grant the role there instead.

## 3. Create the state bucket

```bash
gcloud storage buckets create gs://${PROJECT_ID}-tempura-state \
  --location=${REGION} \
  --uniform-bucket-level-access

gcloud storage buckets add-iam-policy-binding gs://${PROJECT_ID}-tempura-state \
  --member="serviceAccount:${SA}" \
  --role="roles/storage.objectAdmin"
```

Set this bucket as `store.gcs.bucket` in `config.yaml`.

## 4. Store the provider credentials

Create one secret for each credential that `config.yaml` refers to with `${secret:...}`. For example:

```bash
echo -n "your-github-token" | gcloud secrets create github-token --data-file=-

gcloud secrets add-iam-policy-binding github-token \
  --member="serviceAccount:${SA}" \
  --role="roles/secretmanager.secretAccessor"
```

## 5. Route PAM events to Pub/Sub

Create the topic and a log sink that publishes PAM grant events to it:

```bash
gcloud pubsub topics create tempura-pam-events

gcloud logging sinks create tempura-pam-sink \
  pubsub.googleapis.com/projects/${PROJECT_ID}/topics/tempura-pam-events \
  --log-filter='protoPayload.serviceName="privilegedaccessmanager.googleapis.com" AND protoPayload.methodName=~"(CreateGrant|ApproveGrant|DenyGrant|RevokeGrant|WithdrawGrant|PAMActivateGrant|PAMExpireGrant|PAMEndGrant)"'
```

Update existing sinks before upgrading. `PAMActivateGrant` triggers provisioning when a scheduled grant becomes active. `PAMEndGrant` is the event PAM writes when a grant's duration ends, and `WithdrawGrant` is the one it writes when the requester cancels. Without them, cleanup depends on the next reconciliation.

Let the sink publish to the topic:

```bash
SINK_SA=$(gcloud logging sinks describe tempura-pam-sink --format='value(writerIdentity)')

gcloud pubsub topics add-iam-policy-binding tempura-pam-events \
  --member="${SINK_SA}" \
  --role="roles/pubsub.publisher"
```

A project sink sees only the grants of entitlements defined on that project. For entitlements on a folder or an organization, create the sink there with `--include-children`.

## 6. Choose the image

Each release is published to Docker Hub as `reearth/tempura`, for amd64 and arm64. Cloud Run pulls it directly, so there is nothing to build. In production, set `IMAGE` to a specific version from the [releases page](https://github.com/reearth/tempura/releases) instead of `latest`.

You can check that an image was built by this repository's release workflow:

```bash
gh attestation verify oci://${IMAGE} --repo reearth/tempura
```

To build the image yourself instead, push it to Artifact Registry:

```bash
IMAGE=${REGION}-docker.pkg.dev/${PROJECT_ID}/tempura/tempura:latest

gcloud artifacts repositories create tempura \
  --repository-format=docker \
  --location=${REGION}

gcloud auth configure-docker ${REGION}-docker.pkg.dev

docker build --platform=linux/amd64 -t ${IMAGE} .
docker push ${IMAGE}
```

## 7. Upload the configuration

```bash
gcloud secrets create tempura-config --data-file=config.yaml

gcloud secrets add-iam-policy-binding tempura-config \
  --member="serviceAccount:${SA}" \
  --role="roles/secretmanager.secretAccessor"
```

## 8. Deploy to Cloud Run

```bash
gcloud run deploy tempura \
  --image=${IMAGE} \
  --service-account=${SA} \
  --region=${REGION} \
  --memory=512Mi \
  --timeout=300s \
  --set-env-vars="LOG_FORMAT=json" \
  --set-secrets="/config/config.yaml=tempura-config:latest" \
  --args="--config=/config/config.yaml,--plugin-dir=/tmp/plugins" \
  --no-allow-unauthenticated
```

- **Configuration.** The secret is mounted as a file. Give it a directory of its own: Cloud Run mounts the whole directory, so a secret under `/app` would hide the Tempura binary.
- **Plugins.** Tempura downloads provider plugins into `--plugin-dir` at startup, so the path must be writable. Files under `/tmp` are held in memory and count toward the memory limit. Raise `--memory` if you configure several providers.
- **Grant state.** Do not keep it on the instance. Use the bucket from step 3.
- **Lock file.** To verify plugins against a `.terraform.lock.hcl`, mount it as a second secret in another directory and set `TEMPURA_LOCK_FILE` to its path. See [Lock file](configuration.md#lock-file).

Use a separate service account for push delivery:

```bash
gcloud iam service-accounts create tempura-push

gcloud run services add-iam-policy-binding tempura \
  --region=${REGION} \
  --member="serviceAccount:${PUSH_SA}" \
  --role="roles/run.invoker"
```

## 9. Create the push subscription

```bash
CLOUD_RUN_URL=$(gcloud run services describe tempura --region=${REGION} --format='value(status.url)')

gcloud pubsub subscriptions create tempura-push \
  --topic=tempura-pam-events \
  --push-endpoint=${CLOUD_RUN_URL}/api/pubsub \
  --push-auth-service-account=${PUSH_SA} \
  --push-auth-token-audience=${CLOUD_RUN_URL} \
  --ack-deadline=300
```

The ack deadline is how long Pub/Sub waits for Tempura to answer a push. The default is 10 seconds. If provisioning takes longer, Pub/Sub delivers the event again while the first attempt is still running. Set the deadline to the Cloud Run request timeout.

To be alerted when an event cannot be processed, add a [dead-letter topic](https://cloud.google.com/pubsub/docs/handling-failures#dead_letter_topic) to the subscription and alert on it. A revocation that keeps failing otherwise goes unnoticed.

## 10. Schedule reconciliation

Use [Cloud Scheduler](https://docs.cloud.google.com/run/docs/triggering/using-scheduler) to check stored grants even when there are no events.

```bash
gcloud scheduler jobs create http tempura-reconcile \
  --location=${REGION} --schedule="*/5 * * * *" \
  --uri=${CLOUD_RUN_URL}/api/reconcile --http-method=POST \
  --oidc-service-account-email=${PUSH_SA} \
  --oidc-token-audience=${CLOUD_RUN_URL} --attempt-deadline=300s
```

Alert on failed jobs and the recovery warnings and errors below.

## 11. Verify

Check that the service is up and that the plugins are installed:

```bash
TOKEN=$(gcloud auth print-identity-token)

curl -s -H "Authorization: Bearer ${TOKEN}" ${CLOUD_RUN_URL}/health
curl -s -H "Authorization: Bearer ${TOKEN}" ${CLOUD_RUN_URL}/ready
```

Both return `OK`. `/ready` returns `NOT READY` until every plugin is installed.

Then request a grant in PAM, have it approved, and read the logs:

```bash
gcloud logging read 'resource.type="cloud_run_revision" AND resource.labels.service_name="tempura"' \
  --limit=20 \
  --format='value(jsonPayload.msg)'
```

Look for `handling grant approved` followed by `created resource`.

## Reference

### Settings

An environment variable overrides its flag.

| Flag | Environment variable | Default | Description |
| --- | --- | --- | --- |
| `--direct-api` | None | Off | Enable manual PAM reconciliation |
| `--config` | `TEMPURA_CONFIG` | `config.yaml` | Path to the configuration file |
| `--plugin-dir` | `TEMPURA_PLUGIN_DIR` | `./plugins` | Directory for provider plugins |
| `--lock-file` | `TEMPURA_LOCK_FILE` | None | Terraform lock file to verify provider plugins against |
| `--port` | `PORT` | `8080` | HTTP port |
| `--log-level` | `LOG_LEVEL` | `info` | `trace`, `debug`, `info`, `warn`, or `error` |
| `--log-format` | `LOG_FORMAT` | `text` | `text` or `json` |
| `--otlp` | `OTEL_EXPORTER_OTLP_ENDPOINT` | Off | Exports logs over OTLP. Setting the endpoint turns it on |

The container image sets `--config=/app/config.yaml` and `--plugin-dir=/app/plugins` unless you pass `--args`.

### IAM roles

The runtime account needs the first three roles. Only the push account needs the last one.

| Role | On | Purpose |
| --- | --- | --- |
| `roles/privilegedaccessmanager.viewer` | The project, folder, or organization that owns the entitlements | Read the current state of a grant |
| `roles/storage.objectAdmin` | The state bucket | Read and write grant state |
| `roles/secretmanager.secretAccessor` | Each secret | Read the configuration and provider credentials |
| `roles/run.invoker` | The Cloud Run service | Deliver Pub/Sub pushes and scheduled checks |

### Log messages

| Message | Level | Meaning |
| --- | --- | --- |
| `handling grant approved` | Info | Provisioning started |
| `grant already processed, skipping (idempotent)` | Info | A repeated event was ignored |
| `created resource` | Info | A resource was created |
| `handling grant revoked` | Info | Revocation started |
| `deleted resource` | Info | A resource was removed |
| `ignoring grant: not in an actionable state` | Info | The grant needs no action yet |
| `provider connection error, resetting and retrying` | Warn | A provider was restarted |
| `reconciling ended grant` | Warn | A grant still needs cleanup |
| `recovering interrupted grant` | Warn | A worker stopped before finishing |
| `cannot recover resource without a resolved resource_id` | Warn | Investigate missing state |
| `skipping recovery because another grant may own the resource` | Error | Verify ownership manually |
| `grant cleanup failed` | Error | Revocation or rollback failed |
| `grant reconciliation failed` | Error | At least one grant could not be checked or processed |
