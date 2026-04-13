# checkout-cloud-sync

[![CI](https://github.com/commercetools/checkout-cloud-sync/actions/workflows/ci.yml/badge.svg)](https://github.com/commercetools/checkout-cloud-sync/actions)
[![codecov](https://codecov.io/gh/commercetools/checkout-cloud-sync/branch/main/graph/badge.svg)](https://codecov.io/gh/commercetools/checkout-cloud-sync)
[![Docker Pulls](https://img.shields.io/docker/pulls/commercetools/checkout-cloud-sync)](https://hub.docker.com/r/commercetools/checkout-cloud-sync)

<!-- START doctoc generated TOC please keep comment here to allow auto update -->
<!-- DON'T EDIT THIS SECTION, INSTEAD RE-RUN doctoc TO UPDATE -->

- [What is this?](#what-is-this)
- [Prerequisites](#prerequisites)
- [Usage](#usage)
  - [Running the Docker Image](#running-the-docker-image)
    - [Build](#build)
    - [Run](#run)
- [Examples](#examples)
- [Sync Behaviour](#sync-behaviour)
  - [Applications](#applications)
  - [Payment Integrations](#payment-integrations)
- [Scopes](#scopes)

<!-- END doctoc generated TOC please keep comment here to allow auto update -->

### What is this?

A Dockerized CLI application which migrates [commercetools Checkout](https://docs.commercetools.com/checkout) resources between projects — for example when moving between cloud providers or regions.

The following resource types are supported, synced in this order:

- **Applications**
- **Payment Integrations**

Applications are synced first because Payment Integrations reference them by ID. The tool builds a `sourceAppID → targetAppID` map during the application phase and uses it to rewrite references before touching payment integrations.

### Prerequisites

- Docker (to run the image) or Go 1.21+ (to build from source)
- A commercetools API client with Checkout permissions on both source and target projects
- A `config.yml` file — copy the example and fill in your credentials:

  ```bash
  cp config.example.yml config.yml
  ```

  ```yaml
  source:
    project_key: "source-project-key"
    client_id: "sourceClientId"
    client_secret: "sourceClientSecret"
    # OAuth token endpoint (Composable Commerce), not the Checkout API host.
    auth_url: "https://auth.europe-west1.gcp.commercetools.com/oauth/token"
    checkout_api_url: "https://checkout.europe-west1.gcp.commercetools.com"
    # Optional: space-separated OAuth scopes. Omit to use the API client's default scopes.
    scopes: "manage_project"

  target:
    project_key: "target-project-key"
    client_id: "targetClientId"
    client_secret: "targetClientSecret"
    auth_url: "https://auth.eu-central-1.aws.commercetools.com/oauth/token"
    checkout_api_url: "https://checkout.eu-central-1.aws.commercetools.com"
    scopes: ""

  # Map source connector deployment UUIDs to target deployment UUIDs.
  # Required for every Payment Integration that has a connectorDeployment.
  # Connector deployment IDs are environment-specific and will not resolve
  # across cloud providers without an explicit mapping.
  deployment_mapping:
    "source-deployment-uuid": "target-deployment-uuid"
  ```

  > **Note:** `auth_url` and `checkout_api_url` must not have a trailing slash.

- The following fields are **required** to be set on resources that will be synced:

  | Resource | Required Fields |
  |---|---|
  | Application | `key` |
  | Payment Integration | `key` (derived from source ID + name if absent — see [Sync Behaviour](#payment-integrations)) |

### Usage

```
usage: checkout-cloud-sync
 -c, --config <path>   Path to config file (default: config.yml)
 -f, --full            Execute the migration. Omit to perform a dry-run
                       instead (shows what would be created or updated,
                       without making any changes).
```

By default the tool runs in **dry-run** mode: it compares source and target resources and prints a plan without writing anything. Pass `-f` to execute the migration.

#### Running the Docker Image

##### Build

```bash
docker build -t checkout-cloud-sync .
```

##### Run

Mount your `config.yml` at `/app/config.yml` via a volume — credentials must never be baked into the image.

```bash
docker run --rm \
  -v $(pwd)/config.yml:/app/config.yml \
  checkout-cloud-sync
```

### Examples

- To perform a dry-run (default):
  ```bash
  docker run --rm -v $(pwd)/config.yml:/app/config.yml checkout-cloud-sync
  ```

  Example output:
  ```
  === DRY RUN — pass -f to execute ===

  --- Applications ---
  Found 2 application(s) in source project "source-project-key"

    [CREATE] application "my-application"
    [SKIP]   application "existing-app" — already up to date

  Applications: 1 to create, 0 to update, 1 skipped/errors

  --- Payment Integrations ---
  Found 3 payment integration(s) in source project "source-project-key"

    [CREATE] payment integration "credit-card-via-adyen"
    [UPDATE] payment integration "paypal" (target id: abc123, version: 2)
             • action: setStatus
    [SKIP]   payment integration "apple-pay" — already up to date

  Payment integrations: 1 to create, 1 to update, 1 skipped/errors
  ```

- To execute the migration:
  ```bash
  docker run --rm -v $(pwd)/config.yml:/app/config.yml checkout-cloud-sync -f
  ```

- To use a config file at a custom path:
  ```bash
  docker run --rm \
    -v $(pwd)/staging.yml:/app/staging.yml \
    checkout-cloud-sync -c /app/staging.yml -f
  ```

- To build and run without Docker:
  ```bash
  go build -o checkout-cloud-sync .
  ./checkout-cloud-sync -c config.yml        # dry-run
  ./checkout-cloud-sync -c config.yml -f     # execute
  ```

### Sync Behaviour

#### Applications

Applications are matched between source and target by their `key`.

| Condition | Action |
|---|---|
| Key not found in target | `CREATE` |
| Key found, no fields differ | `SKIP` |
| Key found, fields differ | `UPDATE` |

The following update actions are used: `setName`, `setStatus`, `setDescription`, `setApplicationLogo`, `setCountries`, `setAllowedOrigins`, `setPaymentsConfiguration`, `setDiscountsConfiguration`.

Agreements within an application are synced by `name`:

| Condition | Action |
|---|---|
| Agreement name not in target | `addAgreement` |
| Agreement name not in source | `removeAgreement` |
| Agreement exists but differs | `setAgreementName` / `setAgreementType` / `setAgreementStatus` / `setAgreementText` |

#### Payment Integrations

Payment integrations are matched against target resources using a two-step lookup:

1. **Exact key match** — looks up the source key in the target index.
2. **Name fallback** — if no key match, looks up by `name`. When a name match is found with a different key, the target key is considered stale and a `setKey` action is prepended to the update. This handles key renames in the source project.

> **Note:** If multiple target payment integrations share the same name, the name index entry is removed to prevent ambiguous matching. A missing key match in that case results in a new resource being created.

| Condition | Action |
|---|---|
| No match by key or name | `CREATE` |
| Key match, no fields differ | `SKIP` |
| Key match, fields differ | `UPDATE` |
| Name match, key differs | `UPDATE` with `setKey` prepended |

The following update actions are used: `setKey`, `setName`, `setStatus`, `setComponentType`, `setPredicate`, `setDisplayInfo`, `setSortingInfo`, `setAutomatedReversalConfiguration`, `setConnectorDeployment`.

**Key derivation for keyless integrations**

When a payment integration has no `key`, one is derived from the combination of its source **ID** and **name**: `{sanitised-id}-{sanitised-name}`. Using the source ID as a prefix guarantees that two integrations sharing the same display name receive distinct keys.

**Connector deployment mapping**

Connector deployment IDs are environment-specific. Any payment integration that has a `connectorDeployment` **must** have its source deployment UUID listed in `deployment_mapping`. Without a mapping entry the integration is skipped with a clear error:

```
payment integration "credit-card-via-adyen": connectorDeployment "src-uuid" has no entry
in deployment_mapping — add it under deployment_mapping in config.yml and retry
```

**Error handling**

Errors on individual resources are non-fatal. The tool logs each failure, continues processing the remaining resources, and exits with a non-zero status when any error occurred. This means a single bad resource never blocks the rest of the migration.

## Scopes

For least-privilege access, use the following scopes instead of `manage_project`:

| Operation | Source scope | Target scope |
|---|---|---|
| Read applications | `view_checkout_applications:{projectKey}` | — |
| Write applications | — | `manage_checkout_applications:{projectKey}` |
| Read payment integrations | `view_checkout_payment_integrations:{projectKey}` | — |
| Write payment integrations | — | `manage_checkout_payment_integrations:{projectKey}` |
