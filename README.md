# Askable Service

Askable 的业务服务：工作区云同步、冲突处理、桌面更新源，以及崩溃日志和使用统计接收。登录仍由 `auth-service` 负责，订阅和云存储额度所依据的套餐由 `billing-service` 提供。

## Endpoints

| Method | Path | Auth | Description |
|---|---|---|---|
| `GET` | `/healthz` | Public | Health check |
| `GET` | `/v1/releases/latest` | Public | Latest desktop build for channel, platform, and arch |
| `PUT` | `/internal/v1/releases` | `X-SG-Askable-Internal-Token` | Publish or replace a release record |
| `GET` | `/v1/sync/manifest` | User JWT (`X-SG-Identity` or `Authorization: Bearer`) | Cloud workspace revisions |
| `GET` | `/v1/sync/snapshot` | User JWT | Full workspace documents |
| `PUT` | `/v1/sync/documents/{name}` | User JWT | Write one document when `baseRevision` matches |
| `POST` | `/v1/sync/push` | User JWT | Write several documents and return per-document conflicts |
| `POST` | `/v1/telemetry/crash` | Optional user JWT | Accept a crash report |
| `POST` | `/v1/telemetry/usage` | Optional user JWT | Accept a usage event |

Synced documents: `environments`, `collections`, `collection_folders`, `collection_meta`, `spec_folders`, `specs`, `rewrites`, `scripts`, `interception`. Capture traffic, cookies, preferences, and login session stay on the device.

Cloud sync requires Pro or Ultra. Pro quota is 100 MiB, Ultra quota is 1 GiB. A stale `baseRevision` returns HTTP 409.

The release feed also reads GitHub Releases from `ASKABLE_GITHUB_REPO` (default `shiguang-lab/Reqable`). Tagging the desktop repository is enough for update checks once this service can reach GitHub.

## Local run

```bash
ASKABLE_DEV_PLAN=ultra ASKABLE_DATA_DIR=./data go run ./cmd/askable-service
```

`ASKABLE_DEV_PLAN` skips billing and is only for local development. Production must set `ASKABLE_BILLING_INTERNAL_TOKEN` to the same value as billing-service `BILLING_INTERNAL_TOKEN`.

## Publish

Push a `v*` tag. GitHub Actions builds `ghcr.io/shiguang-lab/askable-service` for linux/amd64.
