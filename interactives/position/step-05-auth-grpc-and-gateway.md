# Step 5 Position — Auth, gRPC/Buf & API Gateway

Completed: **Yes (`2026-12-19`)** · [Step 5 Spec](../../docs/step-05-auth-grpc-and-gateway.md) · [Step 5 Q&As](../interview/step-05-auth-grpc-and-gateway.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 5
- `Milestone 1` (`cmd/wallet` `:8081`) was money-safe locally, but had zero authentication, zero gRPC contracts, and accepted untrusted `owner_id` in JSON bodies.

### What Was Implemented in Step 5
- **Ed25519 Keys & `internal/platform/authn/`:**
  - `make keys` (`cmd/auth -gen-keys`) generating `secrets/dev-private.pem` + `secrets/dev-public.pem`.
  - Ed25519 JWT signer/verifier (`EdDSA` pinned, `15m` TTL) + Argon2id PHC hasher with `6`-slot semaphore and constant-timing `DummyVerify`.
- **Auth Service ([cmd/auth](../../cmd/auth/main.go) `:8082` & [internal/auth/](../../internal/auth/service.go)):**
  - [db/auth/migrations/000001_init_auth.{up,down}.sql](../../db/auth/migrations/000001_init_auth.up.sql), [auth.sql](../../db/auth/queries/auth.sql), `authdb` sqlc codegen.
  - Endpoints: `/v1/auth/{register,login,refresh,logout,me}`, `/healthz`, `/readyz` with refresh family reuse revocation.
- **Protobuf, Buf & gRPC ([proto/wallet/v1/wallet.proto](../../proto/wallet/v1/wallet.proto), `:9081`):**
  - `buf.yaml`, `buf.gen.yaml`, `gen/wallet/v1/*`, [internal/platform/grpcx/](../../internal/platform/grpcx/grpcx.go), [internal/wallet/grpc.go](../../internal/wallet/grpc.go), [internal/wallet/walletclient/](../../internal/wallet/walletclient/client.go) (`3s` deadline, read-only retries, `X-Request-ID` & `Authorization` forwarding, tenant `404` checks).
- **API Gateway ([cmd/gateway](../../cmd/gateway/main.go) `:8080`, [internal/gateway/](../../internal/gateway/gateway.go), [internal/platform/ratelimit/](../../internal/platform/ratelimit/ratelimit.go)):**
  - `RequestID -> AccessLog -> Recover -> CORS -> BodyLimit(64KB)`, Lua Redis token bucket (`20/min` IP auth, `120/min` user API, fail-open), reverse proxy `/v1/auth/*` → `:8082`, JSON-to-gRPC translation → `:9081`.

### Verified Checks
- `make keys && make proto && make generate`, `go vet ./...`, `staticcheck ./...`, `go test -count=1 ./...` → **ALL PASS**.
- Auth refresh family revocation, `HS256` alg-confusion rejection, `20/min` token bucket burst (`429`) + Redis fail-open, read-only retry allowlist, and cross-tenant `404` tests passed.
- Live `grpcurl` verified `wallet.v1.WalletService` listing, unauthenticated `Unauthenticated` rejection, and `gateway` (`:8080`) → `auth` (`:8082`) → `grpcurl CreateWallet` (`:9081`).

### What Is Left (`5` Coding Steps Remaining)
- Next: [Step 6](../../docs/step-06-events-outbox-sagas-notifications.md) — NATS JetStream, Postgres transactional outbox (`LISTEN/NOTIFY` + `SKIP LOCKED`), Hold/Capture/Release `transfer` saga (`:8083`), and deduplicated `notification` emails + Mailpit + DLQ (`:8084`).
