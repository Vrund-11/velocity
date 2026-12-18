# Step 0 Position — Prerequisites, Tooling & Repo Setup

Completed: **Yes (`2026-12-19`)** · [Step 0 Spec](../../docs/step-00-prerequisites-and-setup.md) · [Step 0 Q&As](../interview/step-00-prerequisites.md) · [Overall Position](README.md)

---

### Where We Stood Before Step 0
- Workspace had only planning docs; `go`, `make`, `migrate`, `sqlc`, `buf`, `grpcurl`, `helm`, `.gitignore`, `.git`, and GitHub link did not exist on the machine.

### What Was Implemented in Step 0
- **Go & Build CLIs Installed & Verified:**
  - `go1.26.7 windows/amd64`, `GNU Make 4.4.1`, `buf 1.76.0`, `grpcurl v1.9.4`, `helm v4.3.3`
  - `migrate v4.20.1` (`-tags 'postgres'`), `sqlc v1.31.1`, `protoc-gen-go v1.36.12`, `protoc-gen-go-grpc 1.6.2`, `staticcheck 2026.2.2`, `govulncheck v1.11.0`, `benchstat`
  - Existing verified: `git 2.52.0`, `gh 2.105.0` (`Vrund-11`), `docker compose v5.8.1`, `k6 v2.4.0`, `kind v0.33.0`, `kubectl v1.36.1`
  - `C:\Users\vrund\go\bin` added permanently to Windows User `PATH`
- **Git & GitHub Baseline:**
  - Created [.gitignore](../../.gitignore) (`secrets/`, `.env*`, `*.pem`, `*.key`, `bin/`, `dist/`, `coverage.out`, `*.exe`, `*.test`)
  - Initialized `git init -b main` and pushed to `https://github.com/Vrund-11/velocity.git`

### What I Can Do Right Now
- Initialize Go `1.26.7` modules and compile Go binaries, run `sqlc`/`buf`/`migrate`/`staticcheck`/`govulncheck`, push commits via `git` & `gh`.
- Note: Docker Desktop daemon is stopped right now — starting Docker Desktop unlocks Step 1 containers.

### What Is Left After Step 0
- All `10` coding steps (`Step 1` → `Step 10`) remain to be built (`go.mod`, `docker-compose.yml`, `cmd/*`, `internal/*`, `db/*`, `proto/*`, `deploy/*`, CI).

### Plan & Immediate Action for Next Step
- **Next Target:** [Step 1 — Project Setup, Docker Compose & Wallet Skeleton](../../docs/step-01-setup-and-skeleton.md)
- **Before starting Step 1:** Open Docker Desktop and wait until `docker info` succeeds, then run Step 1 (`go mod init`, `docker-compose.yml`, `cmd/wallet/main.go`).
