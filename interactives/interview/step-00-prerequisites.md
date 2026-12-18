# Step 0 Interview Q&As — Prerequisites, Tooling & Repo Layout

Back to [Step 0 Spec](../../docs/step-00-prerequisites-and-setup.md) · [Current Position](../position/README.md) · [Step 0 Position](../position/step-00-prerequisites.md)

---

### Q1. Why install Go `1.26` (`1.26.7`) and lock tool versions before writing code?
**Short Answer:** Stops "works on my laptop, breaks in CI/Docker" bugs.
- Go `1.22+` added `ServeMux` method routing (`"GET /healthz"`), and Go `1.24+` added `b.Loop` benchmarks — older Go versions fail to compile them.
- Keeping Go `1.26.7` locally aligned with `golang:1.26-alpine` (Step 8) and pinning `sqlc`, `buf`, and `migrate` guarantees identical generated files across every machine and CI.

### Q2. Why keep one root folder (`velocity/`) and one `go.mod` for 6 microservices?
**Short Answer:** Atomic commits without cross-repo headaches.
- Protobuf contracts (`proto/wallet/v1`), shared helpers (`internal/platform`), and SQL changes land in **one PR / one commit**.
- Put business code inside `internal/<service>/` so services still talk only over network boundaries (HTTP/gRPC/NATS), never importing each other's internals.

### Q3. Why separate databases per service (`wallet`, `auth`, `transfer`, `notification`, `webhook`) from day one?
**Short Answer:** Postgres blocks cross-database SQL `JOIN`s.
- Putting all 5 databases inside one local Postgres instance gives loose runtime cost locally while strictly preventing shortcut SQL joins between services.
- Moving any heavy service (like `wallet`) onto its own physical DB server later requires changing **1 connection string** and zero code.

### Q4. Why install `sqlc` and `buf` now when Go code hasn't started yet?
**Short Answer:** We treat SQL and `.proto` contracts as compiled code, not strings.
- `sqlc` checks SQL queries against migrations at build time and outputs fast typed `pgx/v5` Go code.
- `buf` lints `.proto` contracts for breaking changes before generating gRPC server/client stubs.

### Q5. Why verify `GOPATH/bin` (`C:\Users\vrund\go\bin`) on Windows `PATH` right away?
**Short Answer:** `go install` succeeds silently even when `PATH` is missing.
- Binaries like `migrate`, `sqlc`, `protoc-gen-go`, and `staticcheck` drop into `$(go env GOPATH)\bin`.
- Without that folder on `PATH`, terminals report `command not found` even though install succeeded.

### Q6. In Step 0's Break-It check, how do you tell a missing CLI error apart from a stopped Docker daemon?
**Short Answer:** Read the exact failure message:
- **Missing CLI / PATH:** PowerShell says `not recognized as the name of a cmdlet...` (terminal cannot find the `.exe`).
- **Stopped Docker Daemon:** `docker` runs, then prints `open //./pipe/dockerDesktopLinuxEngine: The system cannot find the file specified.` (CLI exists, Linux engine is off).
