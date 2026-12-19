# Step 5 Interview Q&As — Auth, Ed25519 JWT, gRPC/Buf & API Gateway

Back to [Step 5 Spec](../../docs/step-05-auth-grpc-and-gateway.md) · [Current Position](../position/README.md) · [Step 5 Position](../position/step-05-auth-grpc-and-gateway.md)

---

### Q1. Why use asymmetric Ed25519 (`EdDSA`) JWTs instead of symmetric `HS256`?
**Short Answer:** Verifiers cannot forge tokens if compromised.
- With `HS256`, every microservice verifying a token holds the same shared secret — compromising `gateway` or `wallet` would let attackers mint admin JWTs.
- With Ed25519, only `auth` holds `AUTH_PRIVATE_KEY`; `gateway` and `wallet` verify tokens locally with `JWT_PUBLIC_KEY` and pin `alg == "EdDSA"` so an `HS256` public-key confusion attack always fails with `401`.

### Q2. How does refresh-token family rotation catch stolen tokens?
**Short Answer:** Replaying any already-rotated refresh token revokes the entire session family immediately.
- Refresh tokens are `32` random bytes stored as SHA-256 digests under a shared `family_id`.
- Each `/v1/auth/refresh` marks `R1` `rotated_at = now()` and issues `R2`. If stolen `R1` is ever sent again, `auth` revokes every token in that `family_id` (`R2` included) and rejects with `401`.

### Q3. Why limit Argon2id hashing with a semaphore and run dummy checks for unknown emails?
**Short Answer:** Stops login spikes from crashing RAM and hides which emails exist.
- Argon2id intentionally uses `64MB` RAM per hash; a buffered semaphore (`6` slots) caps memory so burst logins don't OOM the pod.
- Running a dummy `DummyVerify` on missing emails keeps latency constant against email-enumeration timing probes.

### Q4. Why does `wallet` return `404` instead of `403` when Bob requests Alice's wallet, and which gRPC calls may retry?
**Short Answer:** `404` blocks UUID enumeration; only idempotent reads may retry.
- Returning `403 Forbidden` leaks that another user owns that UUID. Returning `404` hides existence completely.
- `walletclient` retries **only** `GetWallet`, `GetBalance`, and `GetEntries` on `Unavailable`/`Aborted` — never `CreateWallet`, `Deposit`, or `Transfer`.

### Q5. How does Redis token-bucket rate limiting behave if Redis goes down?
**Short Answer:** Logs a warning and **fails open** (`200`), keeping payments available.
- Embedded Lua atomically refills and decrements tokens per IP (`20/min` on `/v1/auth/*`) or per user ID (`120/min` on `/v1/*`) — falling back open if Redis fails.
