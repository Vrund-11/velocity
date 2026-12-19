# Go Payments Backend — Build Guide & Interview Roadmap

A digital wallet and payments backend built in Go across 11 steps (`Step 0`–`Step 10`), covering all 24 episodes of the Go Microservices Payments course.

## Current Project Status
- **Docs:** Ready (`Step 0`–`Step 10` specs and Break-It labs available).
- **Step 0 (Tooling, Git & GitHub):** **Done** (`go1.26.7`, all CLI tools verified, `.gitignore` + `main` connected to `https://github.com/Vrund-11/velocity.git`).
- **Go / Docker Code Built:** `10 / 10` coding steps built (**All Steps 0–10 Complete**; every step cleared Quick Check, Break-It Lab, and automated tests).
- **Workspace Root:** `c:\Users\vrund\OneDrive\Desktop\velocity\`
- **Learning Companions (Markdown files added step-by-step as each step completes):**
  - Project Standing & Progress: [interactives/position/README.md](../interactives/position/README.md) ([Step 0](../interactives/position/step-00-prerequisites.md) · [Step 1](../interactives/position/step-01-setup-and-skeleton.md) · [Step 2](../interactives/position/step-02-double-entry-ledger.md) · [Step 3](../interactives/position/step-03-sqlc-config-and-wallet-api.md) · [Step 4](../interactives/position/step-04-concurrency-and-idempotency.md) · [Step 5](../interactives/position/step-05-auth-grpc-and-gateway.md) · [Step 6](../interactives/position/step-06-events-outbox-sagas-notifications.md) · [Step 7](../interactives/position/step-07-observability.md) · [Step 8](../interactives/position/step-08-testing-ci-and-docker.md) · [Step 9](../interactives/position/step-09-webhooks-fx-risk-and-reconciliation.md) · [Step 10](../interactives/position/step-10-security-perf-k8s-and-chaos.md))
  - Interview Q&As: [Step 0](../interactives/interview/step-00-prerequisites.md) · [Step 1](../interactives/interview/step-01-setup-and-skeleton.md) · [Step 2](../interactives/interview/step-02-double-entry-ledger.md) · [Step 3](../interactives/interview/step-03-sqlc-config-and-wallet-api.md) · [Step 4](../interactives/interview/step-04-concurrency-and-idempotency.md) · [Step 5](../interactives/interview/step-05-auth-grpc-and-gateway.md) · [Step 6](../interactives/interview/step-06-events-outbox-sagas-notifications.md) · [Step 7](../interactives/interview/step-07-observability.md) · [Step 8](../interactives/interview/step-08-testing-ci-and-docker.md) · [Step 9](../interactives/interview/step-09-webhooks-fx-risk-and-reconciliation.md) · [Step 10](../interactives/interview/step-10-security-perf-k8s-and-chaos.md)

## How to Learn & Build Simultaneously
1. Review the step spec in `docs/` (`step-0N-*.md`) to lock in the goal and schema/design rules.
2. Implement **one** step doc at a time and commit each passing step to GitHub.
3. Run that file's **Quick Check** AND **Break-It Lab** to verify both normal flow and failure defenses.
4. Write short simple Q&As in `interactives/interview/` (`.md`) and update `interactives/position/` (`.md`) before moving on.
5. Push clean step commits (`git commit` + `git push`) after every green verification.

## Step Map (24 Episodes → 11 Docs)

| # | Doc | Course Eps | Main Port(s) | What Gets Built |
|---|---|---|---|---|
| 0 | [step-00-prerequisites-and-setup.md](step-00-prerequisites-and-setup.md) | Pre-Ep 1 | — | Tooling check (`go 1.26+`, Docker, `sqlc`, `buf`, `k6`, `kind`), repo layout, 6-service map |
| 1 | `step-01-setup-and-skeleton.md` | Ep 1 | `:8081` | Monorepo, Docker Compose, wallet `/healthz` + graceful shutdown |
| 2 | `step-02-double-entry-ledger.md` | Ep 2 | Postgres `:5432` | Per-service DBs, append-only double-entry ledger, deferred balance trigger |
| 3 | `step-03-sqlc-config-and-wallet-api.md` | Ep 3–5 | `:8081` | `sqlc` + `pgx`, config/logs/errors, keyset pagination, wallet REST API |
| 4 | `step-04-concurrency-and-idempotency.md` | Ep 6–7 | Redis `:6379` | Row-locked transfers, deadlock prevention, retries, Redis + PG idempotency |
| 5 | `step-05-auth-grpc-and-gateway.md` | Ep 8–10 | `:8080`, `:8082`, `:9081` | Argon2id + Ed25519 JWT auth, gRPC/Buf contracts, API gateway + rate limit |
| 6 | `step-06-events-outbox-sagas-notifications.md` | Ep 11–13 | `:8083`, `:8084` | NATS JetStream, transactional outbox, saga transfers, notifications + DLQ |
| 7 | `step-07-observability.md` | Ep 14 | `:16686`, `:9090`, `:3000` | OpenTelemetry, Jaeger tracing, Prometheus RED + business metrics, Grafana |
| 8 | `step-08-testing-ci-and-docker.md` | Ep 15–16 | — | Testcontainers, `checkBooks` invariant, fuzzing, k6, distroless Docker, CI |
| 9 | `step-09-webhooks-fx-risk-and-reconciliation.md` | Ep 17–20 | `:8085` | SSRF-safe signed webhooks, FX conversion, Redis risk engine, reconcile + CSV |
| 10 | `step-10-security-perf-k8s-and-chaos.md` | Ep 21–24 | kind + Toxiproxy | mTLS (`devca`), DB roles, RBAC, `pprof`, bulkhead, Helm/K8s, chaos 6 promises |

## Interview Milestones
- **Milestone 1 — Core Money Safety (Steps 1–4):** Integer cents, append-only ledger, lock ordering (`Read Committed`), atomic idempotency.
- **Milestone 2 — Microservices & Tracing (Steps 5–7) *(Strong Portfolio Cutoff)*:** Ed25519 JWT + token families, transactional outbox, hold/capture saga, async W3C trace propagation.
- **Milestone 3 — Production & Scale (Steps 8–10):** Liveness vs readiness drain, distroless images, webhook SSRF defense, 4+2 FX entries, mTLS, pool bulkheads, chaos testing.

## Simple Study Rule
Never skip straight to Step 10. Pause after **Milestone 1** and **Milestone 2** and clear every `Break-It` lab and `interactives/interview/` Q&A without reading code.
