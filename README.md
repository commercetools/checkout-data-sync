# checkout-cloud-sync

A CLI tool for migrating [commercetools Checkout](https://docs.commercetools.com/checkout) resources between projects — for example when moving from one cloud provider or region to another.

Migrates the following resource types, in order:

1. **Applications** — matched by `key`
2. **Payment Integrations** — matched by `key`, with name-based fallback to detect key renames

---

## Requirements

- Go 1.21+
- A commercetools API client with Checkout permissions on both projects

---

## Installation

### Build from source

```bash
git clone https://github.com/commercetools/checkout-cloud-sync
cd checkout-cloud-sync
go build -o checkout-cloud-sync .
```

### Docker

```bash
docker build -t checkout-cloud-sync .
```

---

## Configuration

Copy the example config and fill in your credentials:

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

### Recommended OAuth scopes

For least-privilege access, use the following scopes instead of `manage_project`:

| Operation | Source scope | Target scope |
|-----------|-------------|--------------|
| Read applications | `view_checkout_applications:{projectKey}` | — |
| Write applications | — | `manage_checkout_applications:{projectKey}` |
| Read payment integrations | `view_checkout_payment_integrations:{projectKey}` | — |
| Write payment integrations | — | `manage_checkout_payment_integrations:{projectKey}` |

---

## Usage

### Dry-run (default)

Shows exactly what would be created or updated — no changes are made:

```bash
./checkout-cloud-sync -c config.yml
```

#### Docker

Mount your `config.yml` at `/app/config.yml` via a volume — credentials must never be baked into the image.

```bash
# Dry-run (default)
docker run --rm -v $(pwd)/config.yml:/app/config.yml checkout-cloud-sync

# Execute migration
docker run --rm -v $(pwd)/config.yml:/app/config.yml checkout-cloud-sync -f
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

### Execute migration

```bash
./checkout-cloud-sync -c config.yml -f
```

### Flags

| Flag | Short | Default | Description |
|------|-------|---------|-------------|
| `--config` | `-c` | `config.yml` | Path to config file |
| `--full` | `-f` | `false` | Execute migration (omit for dry-run) |

---

## Sync behaviour

### Applications

Applications are matched between source and target by their `key`.

| Condition | Action |
|-----------|--------|
| Key not found in target | `CREATE` |
| Key found, no fields differ | `SKIP` |
| Key found, fields differ | `UPDATE` |

The following update actions are used: `setName`, `setStatus`, `setDescription`, `setApplicationLogo`, `setCountries`, `setAllowedOrigins`, `setPaymentsConfiguration`, `setDiscountsConfiguration`.

Agreements within an application are synced by `name`:

| Condition | Action |
|-----------|--------|
| Agreement name not in target | `addAgreement` |
| Agreement name not in source | `removeAgreement` |
| Agreement exists but differs | `setAgreementName` / `setAgreementType` / `setAgreementStatus` / `setAgreementText` |

### Payment Integrations

Payment integrations are matched against target resources using a two-step lookup:

1. **Exact key match** — looks up the source key in the target index.
2. **Name fallback** — if no key match, looks up by `name`. When a name match is found with a different key, the target key is considered stale and a `setKey` action is prepended to the update. This handles the case where a payment integration's key is changed in the source project.

> **Note:** If multiple target payment integrations share the same name, the name index entry is removed to prevent ambiguous matching. In that case, a missing key match results in a new resource being created.

| Condition | Action |
|-----------|--------|
| No match by key or name | `CREATE` |
| Key match, no fields differ | `SKIP` |
| Key match, fields differ | `UPDATE` |
| Name match, key differs | `UPDATE` with `setKey` prepended |

The following update actions are used: `setKey`, `setName`, `setStatus`, `setComponentType`, `setPredicate`, `setDisplayInfo`, `setSortingInfo`, `setAutomatedReversalConfiguration`, `setConnectorDeployment`.

#### Application ID translation

Payment integrations reference their parent application by ID. Since application IDs differ between projects, the tool builds a `sourceAppID → targetAppID` map during the application sync phase and uses it to rewrite references before creating or updating payment integrations in the target.

#### Connector deployment mapping

Connector deployment IDs are environment-specific. Any payment integration that has a `connectorDeployment` **must** have its source deployment UUID listed in `deployment_mapping`. Without a mapping entry the integration is skipped with a clear error:

```
payment integration "credit-card-via-adyen": connectorDeployment "src-uuid" has no entry
in deployment_mapping — add it under deployment_mapping in config.yml and retry
```

---

## Error handling

Errors on individual resources are non-fatal. The tool logs each failure, continues processing the remaining resources, and exits with a non-zero status when any error occurred. This means a single bad resource never blocks the rest of the migration.

---

## Development

```bash
# Run tests
go test ./...

# Run tests with race detector
go test -race ./...

# Run with coverage
go test -cover ./...

# Build
go build -o checkout-cloud-sync .
```

### Project structure

```
checkout-cloud-sync/
├── main.go
├── config.example.yml
├── cmd/
│   └── root.go                       # CLI flags and entry point
└── internal/
    ├── config/
    │   └── config.go                 # YAML config loading and validation
    ├── client/
    │   └── client.go                 # OAuth2 client-credentials HTTP client
    └── sync/
        ├── types.go                  # API types (Application, PaymentIntegration, …)
        ├── applications.go           # Application CRUD + update-action builders
        ├── payment_integrations.go   # Payment integration CRUD + key derivation
        └── syncer.go                 # Orchestration, dry-run plan, ID mapping
```
