# ADR 0001: Modular monolith, manual dependency injection, embedded migrations

- Status: Accepted
- Date: 2026-12-29
- Phase: 1

## Context

Nusantara Finance targets national scale, but the team is starting with a foundation and must deliver verified vertical slices. Microservices would introduce network boundaries, distributed transactions, deployment overhead, and operational failure modes before there is a measured need. A DI framework or code generator would add indirection to a small composition root. Migration files stored only on the host complicate immutable container deployment and CI.

## Decision

1. Build a single Go module organized as a modular monolith. Domain modules will be added under `internal/<domain>` with `domain`, `application`, `infrastructure`, and `delivery` layers only when a real vertical slice exists.
2. Use hand-written constructor injection in `internal/app`. `cmd/api` owns process lifecycle; `internal/app` builds concrete infrastructure, injects interfaces, and registers routes.
3. Define technical capabilities under `internal/platform` and keep business rules out of it.
4. Embed versioned SQL migrations into the Go binaries using `embed.FS` and run them through `golang-migrate`.
5. Run migrations through a dedicated `migrate` binary and Compose one-shot service. Disable API auto-migration in production by configuration validation.

## Consequences

- Transactions across modules remain local database transactions until extraction is justified.
- The composition root is explicit and easy to trace; adding a dependency requires editing constructors, not wiring magic.
- No empty module skeletons; the package tree reflects delivered behavior.
- Containers are self-contained for schema evolution; the same image can run the API or migration job.
- Rollback is an explicit command/job, not an automatic startup side effect. Production auto-migration is rejected.

## Alternatives considered

- **Microservices from day one:** rejected for premature distributed complexity and unclear service boundaries before domain rules are proven.
- **DI framework (wire/fx):** rejected for Phase 1 because constructor wiring is small and easier to understand. Revisit only if construction becomes materially complex.
- **External migration files mounted into containers:** rejected because image and schema bundle can drift and immutable deployment artifacts are preferred.
- **Auto-migrate API startup:** rejected for production because multiple replicas race and a bad migration can take down every new pod. Allowed only as a local explicit flag.

## Extraction trigger (future)

Extract a module into a service only when it has a demonstrated independent scaling, ownership, security, or release-cadence need, and when its data ownership and event contracts are stable. The PostgreSQL schema boundaries are a starting point, not a commitment to one service per schema.
