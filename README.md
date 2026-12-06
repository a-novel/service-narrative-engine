# Service Narrative Engine

The backend of the Narrative Engine, a workstation for writing narratives.

[![X (formerly Twitter) Follow](https://img.shields.io/twitter/follow/agorastoryverse)](https://twitter.com/agorastoryverse)
[![Discord](https://img.shields.io/discord/1315240114691248138?logo=discord)](https://discord.gg/rp4Qr8cA)

<hr />

![GitHub go.mod Go version](https://img.shields.io/github/go-mod/go-version/a-novel/service-narrative-engine)
![GitHub repo file or directory count](https://img.shields.io/github/directory-file-count/a-novel/service-narrative-engine)
![GitHub code size in bytes](https://img.shields.io/github/languages/code-size/a-novel/service-narrative-engine)
[![License: RPL-1.5](https://img.shields.io/badge/license-RPL--1.5-blue)](LICENSE)

![GitHub Actions Workflow Status](https://img.shields.io/github/actions/workflow/status/a-novel/service-narrative-engine/main.yaml)
[![codecov](https://codecov.io/gh/a-novel/service-narrative-engine/graph/badge.svg)](https://codecov.io/gh/a-novel/service-narrative-engine)

![Coverage graph](https://codecov.io/gh/a-novel/service-narrative-engine/graphs/sunburst.svg)

## What it does

The service stores each user's projects, with their logos. It also holds the plugin registry: the published versions of each plugin, which signed-in users read. It serves one public REST API (`cmd/rest`), for any HTTP client, and checks each caller's access token with [JSON Keys](https://github.com/a-novel/service-json-keys).

## Deploying

The service runs as published OCI images plus a PostgreSQL database. The server is stateless and scales to as many replicas as you need behind a load balancer. All state lives in Postgres.

Deploy the images with any container orchestrator. The composition below shows which images to run, how they wire together, and the environment they expect.

| Image                                      | Role                                                                        |
| ------------------------------------------ | --------------------------------------------------------------------------- |
| `service-narrative-engine/rest`            | Public REST API.                                                            |
| `service-narrative-engine/jobs/migrations` | One-shot schema migration job; runs to completion before the server starts. |
| `service-narrative-engine/database`        | PostgreSQL with pgBackRest, or bring your own Postgres.                     |

Pin every image to the same release tag. A production deployment runs `database`, then `migrations` to completion, then any number of `rest` replicas. The server reaches a JSON Keys gRPC server, deployed from that service's own images. Provide `POSTGRES_USER`, `POSTGRES_PASSWORD`, and `POSTGRES_DATABASE` through the orchestrator; store the password as a secret.

```yaml
services:
  postgres-narrative-engine:
    image: ghcr.io/a-novel/service-narrative-engine/database:v1.9.1
    networks: [api]
    environment:
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD}"
      POSTGRES_USER: "${POSTGRES_USER}"
      POSTGRES_DB: "${POSTGRES_DATABASE}"
      POSTGRES_HOST_AUTH_METHOD: scram-sha-256
      POSTGRES_INITDB_ARGS: --auth=scram-sha-256
    volumes:
      - narrative-engine-postgres-data:/var/lib/postgresql/
    # Podman ignores the image's own check, so the dependents' wait needs this one.
    healthcheck:
      test: ["CMD", "pg_isready"]
      interval: 1s
      timeout: 5s
      retries: 10

  migrations-narrative-engine:
    image: ghcr.io/a-novel/service-narrative-engine/jobs/migrations:v1.9.1
    depends_on:
      postgres-narrative-engine: { condition: service_healthy }
    environment:
      POSTGRES_HOST: postgres-narrative-engine
      POSTGRES_PORT: "5432"
      POSTGRES_USER: "${POSTGRES_USER}"
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD}"
      POSTGRES_DATABASE: "${POSTGRES_DATABASE}"
      POSTGRES_TLS_ENABLED: "false"
    networks: [api]

  service-narrative-engine:
    image: ghcr.io/a-novel/service-narrative-engine/rest:v1.9.1
    ports: ["${REST_PORT}:8080"] # the container always listens on 8080
    depends_on:
      postgres-narrative-engine: { condition: service_healthy }
      migrations-narrative-engine: { condition: service_completed_successfully }
    environment:
      POSTGRES_HOST: postgres-narrative-engine
      POSTGRES_PORT: "5432"
      POSTGRES_USER: "${POSTGRES_USER}"
      POSTGRES_PASSWORD: "${POSTGRES_PASSWORD}"
      POSTGRES_DATABASE: "${POSTGRES_DATABASE}"
      POSTGRES_TLS_ENABLED: "false"
      SERVICE_JSON_KEYS_HOST: service-json-keys
      SERVICE_JSON_KEYS_PORT: "8080"
    networks: [api]

networks:
  api:

volumes:
  narrative-engine-postgres-data:
```

### Database image

The database image packages PostgreSQL and pgBackRest on Wolfi. The container build assembles its [package manifest](./builds/database.apko.yaml) with apko, from [locks](./builds/database.apko.lock.json) that pin every package, so an unchanged image rebuilds to the same digest. Building it takes Docker or Podman alone. The image keeps PostgreSQL's standard `POSTGRES_*` initialization variables, the `uuid-ossp` extension and the volume at `/var/lib/postgresql`. Backup scheduling and repository credentials stay with the operator.

### Configuration

Every variable is read from the process environment. `SERVICE_NARRATIVE_ENGINE_ENV_PREFIX` prepends a prefix to every name, so the service can share an environment without collisions.

| Name                     | Description                                                                                                                   | Images                    |
| ------------------------ | ----------------------------------------------------------------------------------------------------------------------------- | ------------------------- |
| `POSTGRES_HOST`          | PostgreSQL hostname or IP address. **Required.**                                                                              | all                       |
| `POSTGRES_PORT`          | PostgreSQL port. Defaults to `5432`.                                                                                          | all                       |
| `POSTGRES_USER`          | PostgreSQL login role. **Required.**                                                                                          | all                       |
| `POSTGRES_PASSWORD`      | PostgreSQL login password. **Required; inject it as a secret.**                                                               | all                       |
| `POSTGRES_DATABASE`      | PostgreSQL database name. **Required.**                                                                                       | all                       |
| `POSTGRES_TLS_ENABLED`   | Encrypt the PostgreSQL connection. Defaults to `true`; disable only when another trusted boundary protects the database link. | all                       |
| `SERVICE_JSON_KEYS_HOST` | Hostname of the JSON Keys gRPC server, which verifies access tokens. Defaults to `localhost`.                                 | `rest`, `standalone-rest` |
| `SERVICE_JSON_KEYS_PORT` | Port of the JSON Keys gRPC server. Defaults to `8080`.                                                                        | `rest`, `standalone-rest` |

<details>
<summary>Optional configuration (server tuning, service tokens, plugin publishing, OpenTelemetry)</summary>

REST tuning (images `rest`, `standalone-rest`):

| Name                                          | Description                                                                                                                                                                                                                                                                       | Default                          |
| --------------------------------------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | -------------------------------- |
| `REST_MAX_REQUEST_SIZE`                       | Maximum request body size, in bytes, on every route. The default fits a batch of items: the 16 MiB a project stores, with room for the rest of the body.                                                                                                                          | `20971520` (20MiB)               |
| `REST_MAX_ITEM_REQUEST_SIZE`                  | Maximum request body size, in bytes, on a route that writes one item. Keep it above `MAX_CONTENT_SIZE` and `MAX_LINKS_SIZE`: a write of an instance carries its content, and a write of its links carries them. The routes a plugin publisher calls read their body under it too. | `5242880` (5MiB)                 |
| `REST_TLS_CERT_FILE`                          | PEM certificate chain the server presents, leaf first. With `REST_TLS_KEY_FILE`, the server serves TLS on its port, and loads the certificate again at the first connection after the file changes, as when cert-manager renews a mounted Secret.                                 |                                  |
| `REST_TLS_KEY_FILE`                           | PEM private key of that certificate.                                                                                                                                                                                                                                              |                                  |
| `REST_CLIENT_IP_HEADER`                       | Header a trusted proxy sets to the visitor IP. Set it only when every request comes through that proxy.                                                                                                                                                                           | TCP peer                         |
| `REST_LIVENESS_PATH`                          | Ping path, which still answers during a planned downtime and skips the rate limit.                                                                                                                                                                                                | `/v1/ping`                       |
| `REST_RATE_LIMITS_ENABLED`                    | Rate-limit each visitor on every route but the ping. Turn off only in test stacks.                                                                                                                                                                                                | `true`                           |
| `REST_RATE_LIMIT`                             | Requests each visitor sends to each route, as `<requests>/<window>`.                                                                                                                                                                                                              | `5/1s`                           |
| `REST_RATE_LIMIT_DOCUMENT_WRITE`              | Writes of a document each signed-in user sends, as `<requests>/<window>`: the creation of instances, a write of a content and a write of the links of an instance, each route on a budget of its own. One more answers 429.                                                       | `3/1m`                           |
| `REST_RATE_LIMIT_PLUGIN_VERSION_WRITE_BURST`  | Versions each API key publishes within a short window, as `<requests>/<window>`. Every request the key signed counts, whatever its answer. One more answers 429.                                                                                                                  | `2/1m`                           |
| `REST_RATE_LIMIT_PLUGIN_VERSION_WRITE`        | Versions each API key publishes within a long window, counted the same way.                                                                                                                                                                                                       | `5/15m`                          |
| `REST_RATE_LIMIT_PLUGIN_MESSAGES_WRITE_BURST` | Writes of the translations of a plugin version each API key sends within a short window, counted as its publications are.                                                                                                                                                         | `2/1m`                           |
| `REST_RATE_LIMIT_PLUGIN_MESSAGES_WRITE`       | Writes of the translations of a plugin version each API key sends within a long window.                                                                                                                                                                                           | `5/15m`                          |
| `REST_RATE_LIMIT_PLUGIN_PROOFS_WRITE_BURST`   | Requests each API key sends to sign plugin versions again within a short window, counted as its publications are.                                                                                                                                                                 | `2/1m`                           |
| `REST_RATE_LIMIT_PLUGIN_PROOFS_WRITE`         | Requests each API key sends to sign plugin versions again within a long window.                                                                                                                                                                                                   | `5/15m`                          |
| `REST_RATE_LIMIT_PLUGIN_CHECKSUMS_READ`       | Pages of plugin version checksums each API key reads, as `<requests>/<window>`. One more answers 429.                                                                                                                                                                             | `30/1m`                          |
| `REST_RATE_LIMIT_STORE_ADDR`                  | Valkey or Redis server (`host:port`) where every replica counts the document write limit and the limits of the routes a plugin publisher calls. Empty counts in each replica. `REST_RATE_LIMIT` keeps counting per replica.                                                       |                                  |
| `REST_RATE_LIMIT_STORE_USERNAME`              | The store's ACL user. It needs `MGET`, `INCRBY`, `EXPIRE`, `MULTI`, `EXEC` and `PING` on the `httprate:*` keys.                                                                                                                                                                   | `default`                        |
| `REST_RATE_LIMIT_STORE_PASSWORD`              | The user's password. **Inject it as a secret.**                                                                                                                                                                                                                                   |                                  |
| `REST_TIMEOUT_READ`                           | Read timeout.                                                                                                                                                                                                                                                                     | `15s`                            |
| `REST_TIMEOUT_READ_HEADER`                    | Header read timeout.                                                                                                                                                                                                                                                              | `3s`                             |
| `REST_TIMEOUT_WRITE`                          | Write timeout.                                                                                                                                                                                                                                                                    | `30s`                            |
| `REST_TIMEOUT_IDLE`                           | Idle keep-alive timeout.                                                                                                                                                                                                                                                          | `60s`                            |
| `REST_TIMEOUT_REQUEST`                        | Per-request timeout.                                                                                                                                                                                                                                                              | `60s`                            |
| `REST_TIMEOUT_SHUTDOWN`                       | Graceful shutdown budget. With the 2-second telemetry flush after it, it fits Kubernetes' 30 seconds before `SIGKILL`.                                                                                                                                                            | `6s`                             |
| `REST_CORS_ALLOWED_ORIGINS`                   | CORS allowed origins.                                                                                                                                                                                                                                                             | `*`                              |
| `REST_CORS_ALLOWED_HEADERS`                   | CORS allowed headers.                                                                                                                                                                                                                                                             | `*`                              |
| `REST_CORS_ALLOWED_METHODS`                   | CORS allowed methods, comma-separated.                                                                                                                                                                                                                                            | `HEAD,GET,POST,PUT,PATCH,DELETE` |
| `REST_CORS_ALLOW_CREDENTIALS`                 | CORS allow-credentials flag.                                                                                                                                                                                                                                                      | `false`                          |
| `REST_CORS_MAX_AGE`                           | CORS max-age, in seconds.                                                                                                                                                                                                                                                         | `3600`                           |

Document caps (images `rest`, `standalone-rest`). The server stores the documents of a project, the content and the links of its instances, without reading what they mean, so these caps are the only rules it holds them to. A document past one answers `422`, and a project that holds as many instances as it may answers `409`:

| Name                         | Description                                                                                         | Default          |
| ---------------------------- | --------------------------------------------------------------------------------------------------- | ---------------- |
| `MAX_CONTENT_SIZE`           | Maximum size of the content of an instance, in bytes of JSON, with each number written in full.     | `4194304` (4MiB) |
| `MAX_DOCUMENT_DEPTH`         | How deep a content may nest its arrays and objects.                                                 | `32`             |
| `MAX_INSTANCES_PER_PROJECT`  | Maximum instances in a project. A project that already holds more keeps them, and creates no other. | `50`             |
| `MAX_LINKS`                  | Maximum links an instance stores.                                                                   | `20000`          |
| `MAX_LINKS_SIZE`             | Maximum size of the links of an instance, in bytes of JSON.                                         | `2097152` (2MiB) |
| `MAX_LINK_TARGET_LENGTH`     | Maximum length of the target of either end of a link, in characters.                                | `200`            |
| `MAX_LINK_RELATIONSHIP_SIZE` | Maximum size of the relationship of a link, in bytes.                                               | `1024` (1KiB)    |

Service tokens (images `rest`, `standalone-rest`). Without `SERVICE_TOKEN_ISSUER`, the server refuses to start, unless `SERVICE_ISSUER_OPTIONAL` lets it take every request: the `standalone-rest` image sets it for local, test and consumer stacks, and production never does. With it, the server refuses a request unless its `X-Service-Authorization` header carries a token from an allowed caller. The check runs before the server reads `REST_CLIENT_IP_HEADER` or counts a rate limit, so only an allowed caller names the visitor IP. The ping stays open for probes. Each service the server calls has its own audience, so each connection sends its own token:

| Name                           | Description                                                                                                                                                                                                                                                                 | Default |
| ------------------------------ | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------- |
| `SERVICE_TOKEN_ISSUER`         | Issuer of the service tokens the server accepts, such as a GKE cluster's `https://container.googleapis.com/v1/projects/<project>/locations/<location>/clusters/<cluster>`. The server reads its keys through its OpenID discovery document, so it needs egress to its host. |         |
| `SERVICE_TOKEN_AUDIENCE`       | Audience the server answers to. Each caller's projected token names it.                                                                                                                                                                                                     |         |
| `SERVICE_TOKEN_CALLERS`        | Service accounts allowed to call, comma-separated, each as `system:serviceaccount:<namespace>:<name>`.                                                                                                                                                                      |         |
| `SERVICE_ISSUER_OPTIONAL`      | Set to `true` to start without `SERVICE_TOKEN_ISSUER` and take every request. The `standalone-rest` image sets it; never set it in production.                                                                                                                              | `false` |
| `SERVICE_JSON_KEYS_TOKEN_PATH` | File the kubelet projects the service's token for the JSON Keys audience into. When set, the JSON Keys connection sends that token with every call, over TLS once `SERVICE_JSON_KEYS_TLS` is set.                                                                           |         |
| `SERVICE_JSON_KEYS_TLS`        | Dial JSON Keys over TLS once `SERVICE_JSON_KEYS_TOKEN_PATH` is set, verifying its certificate for `SERVICE_JSON_KEYS_HOST` against the system roots, which `SSL_CERT_DIR` extends.                                                                                          | `false` |

Plugin publishing (images `rest`, `standalone-rest`). Four routes take no session: their caller signs each request with a system API key, an Ed25519 key pair, and names the permission of the route in the token's `scope`.

- `POST /v1/plugin/version` publishes a version: `narrative:plugin:publish`.
- `PUT /v1/plugin/version/messages` replaces translations of a published version, which keeps its proof: `narrative:plugin:messages:write`.
- `PUT /v1/plugin/versions/proofs` signs published versions again, as a publisher does once its key leaked: `narrative:plugin:proofs:write`.
- `GET /v1/plugin/versions/checksums` lists every version with the checksums a new proof carries: `narrative:plugin:checksums:read`.

The section `apiKeys` of [`permissions.config.yaml`](internal/config/permissions.config.yaml) grants the four to the purpose `publish-narrative-engine-plugin`. A permission taken out of it refuses its route to every key with `403`. The server holds no key: it verifies each request, and each proof, through JSON Keys, which holds the public key in `API_KEYS_PUBLISH_NARRATIVE_ENGINE_PLUGIN`, a setting its own README documents. A request without a token answers `401`, and so does one whose token JSON Keys refuses or names another route's permission. A version keeps the `iat` of the token of the last write of its translations, and a write signed no later answers `409`. `SERVICE_ISSUER_OPTIONAL` admits a request without a token on every route but the one that signs versions again, which takes a key on every stack. A stack that runs without service tokens also publishes without a key, and its versions carry no proof. By default each API key sends each write 2 requests a minute and 5 in 15 minutes, and reads 30 pages of checksums a minute: one more answers `429` with `Retry-After`. A request without a token counts on the rate of every route alone.

Database connection pool (server images). The limits are **per process**. The database's `max_connections` has to cover every replica plus the migration job; the stock `postgres` default is 100.

| Name                      | Description                               | Default |
| ------------------------- | ----------------------------------------- | ------- |
| `POSTGRES_MAX_OPEN_CONNS` | Maximum open connections to the database. | `20`    |
| `POSTGRES_MAX_IDLE_CONNS` | Maximum connections kept open while idle. | `20`    |

Planned downtime (server images):

| Name             | Description                                                                                                                                                                             | Default |
| ---------------- | --------------------------------------------------------------------------------------------------------------------------------------------------------------------------------------- | ------- |
| `DOWNTIME_START` | When a planned downtime starts, in RFC 3339. From then until it is removed, even past the announced end, the server answers `503` except for the ping, and starts without the database. |         |

Logs and tracing: OpenTelemetry exports to standard output, or over OTLP/HTTP once an endpoint is set (all server images):

| Name                             | Description                                                                                                      | Default                    |
| -------------------------------- | ---------------------------------------------------------------------------------------------------------------- | -------------------------- |
| `OTEL`                           | Enable OTel tracing; the variables below pick the exporter.                                                      | `false`                    |
| `OTEL_EXPORTER_OTLP_ENDPOINT`    | Base URL of the OTLP/HTTP backend. When set, traces and logs export there, and the servers write no request log. |                            |
| `OTEL_EXPORTER_OTLP_HEADERS`     | Headers each export sends, such as the backend's key. Inject it as a secret.                                     |                            |
| `OTEL_EXPORTER_OTLP_COMPRESSION` | `gzip` compresses each export.                                                                                   |                            |
| `OTEL_SERVICE_NAME`              | Service name every span and log record carries.                                                                  |                            |
| `APP_NAME`                       | Application name attached to traces and logs.                                                                    | `service-narrative-engine` |

</details>

## Using the client packages

The JavaScript / TypeScript client talks REST, for frontends and Node services. The snippet is the **minimum viable call**. Your editor's intellisense and the [API reference](https://a-novel.github.io/service-narrative-engine) cover the full surface.

### JavaScript / TypeScript (REST)

The package is published to GitHub Packages, which requires a Personal Access Token with the `read:packages` scope even for public packages ([why](https://github.com/orgs/community/discussions/23386#discussioncomment-3240193)). Add to `.npmrc` (project root or `$HOME`):

```ini
@a-novel:registry=https://npm.pkg.github.com
@a-novel-kit:registry=https://npm.pkg.github.com
//npm.pkg.github.com/:_authToken=${YOUR_PERSONAL_ACCESS_TOKEN}
```

```bash
pnpm add @a-novel/service-narrative-engine-rest
```

```typescript
import { NarrativeEngineApi } from "@a-novel/service-narrative-engine-rest";

const api = new NarrativeEngineApi("http://service-narrative-engine:8080");

await api.ping();
```

Every resource helper acts for a signed-in user, and takes that user's access token from the authentication service:

```typescript
import { Language, projectCreate } from "@a-novel/service-narrative-engine-rest";

const project = await projectCreate(api, accessToken, { title: "Les Heures claires", language: Language.Fr });
```

## Running locally

The **standalone** images bundle a server with the migrations, which they apply on every boot. Use them for a throwaway instance without the dev toolchain, never for a deployment with several replicas. Run a JSON Keys server beside it, as its own README shows.

```yaml
services:
  postgres-narrative-engine:
    image: ghcr.io/a-novel/service-narrative-engine/database:v1.9.1
    networks: [api]
    environment:
      POSTGRES_PASSWORD: postgres
      POSTGRES_USER: postgres
      POSTGRES_DB: postgres
      POSTGRES_HOST_AUTH_METHOD: scram-sha-256
      POSTGRES_INITDB_ARGS: --auth=scram-sha-256
    # Podman ignores the image's own check, so the dependents' wait needs this one.
    healthcheck:
      test: ["CMD", "pg_isready"]
      interval: 1s
      timeout: 5s
      retries: 10

  service-narrative-engine:
    image: ghcr.io/a-novel/service-narrative-engine/standalone-rest:v1.9.1
    ports: ["${REST_PORT}:8080"]
    depends_on:
      postgres-narrative-engine: { condition: service_healthy }
    environment:
      POSTGRES_HOST: postgres-narrative-engine
      POSTGRES_USER: postgres
      POSTGRES_PASSWORD: postgres
      POSTGRES_DATABASE: postgres
      POSTGRES_TLS_ENABLED: "false"
      SERVICE_JSON_KEYS_HOST: service-json-keys
    networks: [api]

networks:
  api:
```

## Contributing

Platform setup and the day-to-day commands live in the [developer guide](https://a-novel-kit.github.io/stack/). This repository's own concepts and local commands are in [CONTRIBUTING.md](./CONTRIBUTING.md).
