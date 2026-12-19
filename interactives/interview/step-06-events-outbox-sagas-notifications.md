# Step 6 Interview Q&As — Outbox, NATS JetStream, Transfer Sagas & Notifications

Back to [Step 6 Spec](../../docs/step-06-events-outbox-sagas-notifications.md) · [Current Position](../position/README.md) · [Step 6 Position](../position/step-06-events-outbox-sagas-notifications.md)

---

### Q1. What is the dual-write problem, and how does the transactional outbox fix it?
**Short Answer:** Postgres and NATS cannot share one transaction — the outbox bridges them reliably.
- If you commit Postgres and then call `nats.Publish()`, a crash in between drops the event permanently; publishing before commit emits phantom events if Postgres rolls back.
- Saving the event into an `outbox` table inside the **same DB transaction**, then relaying it asynchronously (`LISTEN outbox` + `FOR UPDATE SKIP LOCKED` + `Nats-Msg-Id`), guarantees at-least-once delivery.

### Q2. Why does the `transfer` saga Hold funds first instead of crediting Bob and compensating later?
**Short Answer:** Crediting Bob too early lets Bob withdraw or spend unverified money before rollback runs.
- `Hold` moves funds from Alice into our internal `holds` escrow account (`normal_balance = 'debit'`).
- If destination `Capture` is permanently refused (e.g. Bob is `frozen = true`), `Release` simply returns our own escrow funds back to Alice (`compensating -> reversed`).

### Q3. What should the saga do when `Capture` hits a transient gRPC timeout/network outage?
**Short Answer:** Retry `Capture` with backoff — **never** auto-release the hold on network uncertainty.
- The RPC might have actually succeeded on `wallet` before the network dropped.
- Only permanent business refusals (`FailedPrecondition`, `NotFound`, `InvalidArgument`) trigger `compensating -> Release`.

### Q4. Why does `notification` insert `event_id` into `notifications` (`ON CONFLICT DO NOTHING`) *before* calling SMTP?
**Short Answer:** Prevents duplicate emails under at-least-once NATS delivery.
- Opening a DB transaction and claiming `event_id` first means a redelivered event gets `0` rows affected, skips SMTP, and immediately calls `msg.Ack()`.
- If Mailpit/SMTP fails transiently, rolling back the tx leaves `event_id` unclaimed so `NakWithDelay` retries cleanly once SMTP returns.

### Q5. How do poison messages avoid blocking healthy notifications on the stream?
**Short Answer:** Route invalid payloads or events hitting `MaxDeliver: 5` into `dead_letters` and call `msg.Term()`.
- Calling `Term()` stops NATS from infinitely redelivering malformed JSON or missing user records while preserving the exact event payload in Postgres for inspection and `-replay-dead-letters` recovery.
