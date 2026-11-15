# Writing a realistic ticket backlog for one project

Given to one agent per project (`corpus/<project>.json`). The projects and their topic lists:

- **ledger**: a Go payments and billing service (Postgres, Kafka, Stripe and Adyen): idempotency keys,
  webhooks and signature checks, refunds, chargebacks, currency rounding and minor units, FX, invoice
  PDFs, proration, dunning, double-entry invariants, reconciliation against settlement files, tax
  (GST/HST/VAT), PCI scope, the outbox pattern, consumer lag, migrations, the admin dashboard, 3DS.
- **atlas**: a React Native field-technician app: offline-first sync on SQLite, push (APNs/FCM),
  deep and universal links, maps and GPS, photo uploads, background tasks, biometrics and the
  Keychain/Keystore, crash reporting, store review, accessibility, dark mode, EN/FR, Hermes, Expo
  upgrades, OTA updates, ANRs, battery drain.
- **pipeline**: a data platform: Airflow, dbt, a warehouse, Debezium CDC from Postgres, Parquet,
  Spark, data-quality checks, late data, schema drift, backfills, partition pruning and cost, SCD2,
  PII masking, lineage, freshness SLAs, broken dashboards, timezone and DST bugs, deduplication.
- **infra**: a platform team: Kubernetes, OpenTofu, Helm, GitLab runners, image builds, cert-manager,
  DNS, ingress, node pools and autoscaling, Prometheus alerts, logging, Vault, backups and restore
  drills, cost, WireGuard, patching, runbooks, incident follow-ups, disk pressure, OOMKills.
- **relay**: an LLM-agent orchestration platform: tool calling, prompt templates and caching, context
  management and compaction, token budgets, 429/overloaded retries, streaming, sandboxes, MCP
  connections, evals, guardrails, a web console, hand-offs, memory, structured-output failures,
  tool-schema validation, model upgrades, OpenTelemetry.
- **tracker**: a work tracker for agent teams (Go, SQLite, Svelte UI, CLI, MCP): leases and
  heartbeats, dependencies and cycles, search, WebSocket/SSE reconnects, cursors and resume, event
  replay, backup/restore, tokens and scopes, the board, CLI output, MCP tool descriptions, batches
  with temp ids, version conflicts, labels and statuses, performance at 20k tickets, flaky tests,
  releases. Its vocabulary deliberately overlaps the qtsim background tickets, so its tickets must be
  told apart by their details.

## The brief

Write exactly 60 tickets for the project as a JSON array, keys `<project>-01` … `<project>-60`:

    {"key", "title", "body" (markdown), "labels" (kind:bug|feature|chore|perf|docs plus one or two
     area:*), "status" (backlog|todo|in_progress|in_review|done|cancelled), "priority" (0-3),
     "comments": [{"body"}]}

Roughly half done. It must look like a real team's tracker, not a textbook:

- Vary the style: terse agent-written specs, rambling human reports, checklists, repro steps, pasted
  traces / logs / SQL / config, acceptance criteria. Bodies are 30–350 words; a few are one line.
- Use concrete identifiers the way real tickets do: function and type names, file paths, env vars,
  error messages, HTTP codes, versions, metric names, references to other tickets by key.
- About 45% of tickets have 1–6 comments. Comments are where discoveries land: root causes,
  workarounds, decisions, reviewer pushback. At least 12 tickets carry an important fact **only** in
  a comment.
- Six clusters of 2–4 related but distinct tickets on the same component, which share vocabulary
  and are easy to confuse.
- Some titles are vague or misleading ("Weird totals on invoices", "Follow-up to ledger-12"), with
  the substance only in the body and comments.
- Use synonyms and jargon inconsistently across tickets (refund / reversal; webhook / callback).
- Plain English, a Canadian team, first names only (maya, jon, priya) or agent names (impl-ada,
  review-bo).
