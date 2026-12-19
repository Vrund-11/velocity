# Step 5: Auth Service, gRPC Contracts & API Gateway (Ep 8–10)

**Companions:** [Step 5 Q&As](../interactives/interview/step-05-auth-grpc-and-gateway.md) · [Step 5 Position](../interactives/position/step-05-auth-grpc-and-gateway.md) · [Current Position](../interactives/position/README.md)

## Goal
Split the monolith into cooperating microservices: add `auth` (Argon2id + Ed25519 JWTs + rotating refresh token families), expose `wallet` over gRPC with Buf contracts, and place one API `gateway` in front with Redis token-bucket rate limiting.

## Mental Model (Plain English)
- **Asymmetric JWTs (Ed25519) vs HS256:** With symmetric HS256, every service that verifies tokens holds the shared secret and can therefore *forge* tokens if compromised. With Ed25519 (`EdDSA`), only `auth` owns `AUTH_PRIVATE_KEY` to sign JWTs; `gateway` and `wallet` verify tokens locally using `JWT_PUBLIC_KEY`.
- **Refresh token family rotation:** Storing only SHA-256 digests prevents a DB dump from hijacking sessions. Rotating on every refresh catches theft: if an already-rotated token (`R1`) ever reappears after `R2` was issued, revoke the entire `family_id` immediately so attacker and victim both re-authenticate.
- **Single public edge (`gateway`) + ownership transition:** External clients hit `:8080` over JSON/HTTP. Earlier in Step 3, `POST /v1/wallets` accepted `owner_id` in the JSON body; now `gateway` forwards the `Authorization: Bearer ...` token in gRPC metadata, `wallet` verifies it via `authn`, and derives `callerID` strictly from the verified JWT `sub` claim.

## Build Spec for Antigravity

### 1. Ed25519 Keys (`make keys`) & Auth Service (`cmd/auth`, `:8082`)
- **Keypair Generation & Env Vars (`Makefile`):**
  - Add `make keys` creating `secrets/dev-private.pem` (PKCS#8 Ed25519 private key) and `secrets/dev-public.pem` (SPKI public key, `kid: "dev-1"`):
    - Unix/Git-Bash (`openssl`): `openssl genpkey -algorithm Ed25519 -out secrets/dev-private.pem && openssl pkey -in secrets/dev-private.pem -pubout -out secrets/dev-public.pem`
    - Cross-platform Windows fallback (if `openssl` is not on `PATH`): invoke a tiny Go tool/command (`go run ./cmd/auth -gen-keys` or `internal/platform/authn/genkeys`) using `crypto/ed25519` + `crypto/x509.MarshalPKCS8PrivateKey` / `MarshalPKIXPublicKey` + `encoding/pem`.
  - **Env var wiring:**
    - `auth` reads `AUTH_PRIVATE_KEY` (file path e.g. `secrets/dev-private.pem` or inline PEM) + `JWT_PUBLIC_KEY` + `JWT_KID=dev-1`.
    - `gateway` and `wallet` read **only** `JWT_PUBLIC_KEY` (e.g. `secrets/dev-public.pem`) — never `AUTH_PRIVATE_KEY`.
- **Migrations (`db/auth/migrations/000001_init_auth.up.sql` + `.down.sql`):**
  - Enable `citext`; `users(id UUID PK DEFAULT gen_random_uuid(), email CITEXT UNIQUE NOT NULL, password_hash TEXT NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`.
  - `refresh_tokens(id UUID PK DEFAULT gen_random_uuid(), user_id UUID NOT NULL REFERENCES users(id), token_hash BYTEA UNIQUE NOT NULL, family_id UUID NOT NULL, parent_id UUID, rotated_at TIMESTAMPTZ, revoked_at TIMESTAMPTZ, expires_at TIMESTAMPTZ NOT NULL, created_at TIMESTAMPTZ NOT NULL DEFAULT now())`.
- **Passwords:** Argon2id PHC format, constant-time compare (`subtle.ConstantTimeCompare`), semaphore bounding concurrent hashes (`4–8` slots so login floods cannot OOM RAM). Always run a dummy Argon2id verify when email is unknown so timing stays constant.
- **Access & Refresh Tokens (`internal/platform/authn/`):**
  - Access JWT: `alg: EdDSA`, `kid: "dev-1"`, `15m` TTL, `sub = user_id`. Shared verifier strictly requires `alg == "EdDSA"` (rejects `HS256`/`none`).
  - Refresh tokens: `32` CSPRNG bytes returned to client, stored as SHA-256 digest. On refresh: if `rotated_at IS NOT NULL` or `revoked_at IS NOT NULL`, execute `UPDATE refresh_tokens SET revoked_at = now() WHERE family_id = $1 AND revoked_at IS NULL` and return `401`.
- **Endpoints:** `POST /v1/auth/register`, `POST /v1/auth/login`, `POST /v1/auth/refresh`, `POST /v1/auth/logout`, `GET /v1/auth/me`.

### 2. gRPC, Buf & Ownership Transition (`proto/wallet/v1/wallet.proto`, `:9081`)
- Add `buf.yaml` and `buf.gen.yaml` generating `gen/wallet/v1/` (`protoc-gen-go` + `protoc-gen-go-grpc`); add `proto: buf lint && buf generate` to `Makefile`.
- `WalletService` RPCs: `CreateWallet`, `GetWallet`, `GetBalance`, `Deposit`, `GetEntries`, `Transfer`. Enable gRPC server reflection in `dev` for `grpcurl`.
- `internal/platform/grpcx/`: map `apperr` → gRPC status codes (`NotFound`, `AlreadyExists`, `InvalidArgument`, `FailedPrecondition`, `Unauthenticated`, `PermissionDenied`) + `errdetails.BadRequest` / `errdetails.ErrorInfo`; unary interceptor chain `RequestID` → `Log` → `Recover` → `Errors` → `authn` (skip `/grpc.health.v1.Health/` and reflection).
- `internal/wallet/walletclient/`: shared `*grpc.ClientConn`, `3s` default client timeout interceptor, request ID + `authorization` metadata forwarding, retry **only** idempotent reads (`GetWallet`, `GetBalance`, `GetEntries`) on `Unavailable`/`Aborted`.
- **Ownership Transition (`gateway` → gRPC → `wallet`):**
  1. `gateway` checks caller JWT via `authn` (on protected `/v1/wallets*` and `/v1/transfers`), forwards raw `Authorization: Bearer ...` in outgoing gRPC metadata.
  2. `wallet` `authn` interceptor re-verifies JWT using `JWT_PUBLIC_KEY` (defense-in-depth) and stores `callerID` (`sub`) in `context.Context`.
  3. `CreateWallet` ignores/drops untrusted `owner_id` body input and creates the wallet owned by `callerID`.
  4. `GetWallet`, `GetBalance`, `Deposit`, `GetEntries`, and `Transfer` check `account.owner_id == callerID`; cross-tenant access returns `NotFound` (`404`, never `403`, avoiding wallet ID enumeration). Scope idempotency keys by `callerID`.

### 3. API Gateway (`cmd/gateway`, `:8080`) & Tests
- Outer chain: `RequestID` → `AccessLog` → `Recover` → `CORS` (explicit origin allowlist) → `BodyLimit` (`64KB`).
- Rate limiter (`internal/platform/ratelimit/`): atomic Redis **token bucket** via embedded Lua script (`20/min` per IP on `/v1/auth/*`, `120/min` per user ID on `/v1/*`; **fail open** with warning log if Redis is down).
- Routing:
  - `/v1/auth/*` → `httputil.ReverseProxy` (`Rewrite` preserving `X-Request-ID` & `X-Forwarded-For`) to `auth` (`:8082`).
  - `/v1/wallets*`, `/v1/transfers` → JSON-to-gRPC translation via `walletclient`.
- **Test expectations:** Unit/integration tests covering (1) Argon2id semaphore bounded concurrency + timeout/cancellation, (2) refresh-token reuse triggering `family_id`-wide revocation, and (3) gateway Redis token bucket burst limit (`429`) + Redis-down fail-open behavior.

## Code-Reading Checkpoints
1. `internal/platform/authn/`: Confirm verifier rejects non-`EdDSA` headers (`alg` pinning) and reads only `JWT_PUBLIC_KEY`.
2. `internal/wallet/`: Confirm `owner_id` comes exclusively from verified context `callerID`, and `owner_id != callerID` maps to `apperr.NotFound` (`404`).
3. `internal/wallet/walletclient/`: Confirm retry interceptor excludes `CreateWallet`, `Deposit`, and `Transfer` (never retries writes blindly).

## Quick Check
- `make keys && make proto`, start `auth`, `wallet`, `gateway`:
- Verify gRPC directly with `grpcurl` (Ep 9):
  - `grpcurl -plaintext localhost:9081 list` → shows `wallet.v1.WalletService`
  - `grpcurl -plaintext localhost:9081 describe wallet.v1.WalletService`
  - `grpcurl -plaintext -H "authorization: Bearer $ALICE_TOKEN" -d '{"name":"Main","currency":"USD"}' localhost:9081 wallet.v1.WalletService/CreateWallet` → succeeds
  - Omit `-H authorization` → fails with `Unauthenticated`.
- Register Alice & Bob via `:8080`, create Alice's wallet, confirm Bob receives `404` on Alice's wallet ID.

## Break-It Lab (Try to Break It)
1. **HS256 vs Ed25519 forgery probe:** Sign a forged JWT using `secrets/dev-public.pem` as an `HS256` HMAC secret (classic algorithm-confusion attack) or tamper with `sub` under another key → `authn` strictly pins `EdDSA` and rejects with `401`.
2. **Stolen refresh-token replay:** Login as Alice → refresh (`R1` → `R2`) → replay stale `R1` → verify `401`, AND confirm `R2` now also fails `401` (entire `family_id` revoked).
3. **Cross-user wallet `404` check:** Send Bob's JWT to `GET /v1/wallets/<alice-wallet-id>` → must return `404`, not `403` or `200`.
4. **Rate-limit burst & Redis-down fail-open:** Fire 25 rapid `POST /v1/auth/login` requests → observe `429 Too Many Requests` after 20. Then `docker compose stop redis` and send a valid request → gateway logs Redis warning and still routes cleanly (**fail open**).

## Interview Prep
- **Why Ed25519 JWTs instead of HS256?** Asymmetric verification lets `gateway` and `wallet` verify signatures with `JWT_PUBLIC_KEY` only; a compromised downstream service cannot mint forged tokens.
- **How do you catch a stolen refresh token?** Rotate on every refresh and bind tokens via `family_id`. Reusing any rotated token proves theft and revokes the entire family immediately.
