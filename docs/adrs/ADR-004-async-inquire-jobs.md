# ADR-004: Database-Backed Asynchronous `inquire` Jobs

## Status

Accepted. Supersedes the two-service `mcp.NewServer` signature in
[ADR-003](ADR-003-publishing-the-mcp-server.md).

## Context

`AnalysisService.Inquire` searches OpenAlex for seed works, fetches their
referenced works in batches, runs the SAP Tree of Science algorithm, and writes
the citation graph to SQLite. Depending on `limit` and OpenAlex latency, a fresh
inquiry commonly takes 30–60+ seconds.

When the MCP `inquire` tool blocked for the entire pipeline, clients with hard
per-tool-call timeouts (often 20–60 seconds) aborted the call before the
collection finished building.

At the same time, [ADR-003](ADR-003-publishing-the-mcp-server.md) allows hosts
to construct a fresh `mcp.NewServer` per HTTP request or per user. Storing
in-flight job state inside `*mcp.Server` would lose track of running jobs across
requests and leave no clean integration point for distributed or serverless
deployments.

## Decision

Introduce a database-backed asynchronous job layer for MCP inquiries while
keeping `AnalysisService.Inquire` synchronous for the CLI and Go library
callers.

### 1. Durable job state in SQLite (`repository/`)

Job state lives in an `inquire_jobs` table (`000006_add_inquire_jobs`) with:

- Status lifecycle: `pending` → `running` → `completed` | `failed`.
- Stage tracking: `queued`, `fetching_seeds`, `enriching`, `scoring`, `storing`,
  `done`.
- A partial unique index on `query_hash` where
  `status IN ('pending', 'running')` so concurrent calls for the same normalized
  query and limit attach to the existing active job instead of triggering
  duplicate OpenAlex fetches.
- `PRAGMA busy_timeout=5000` on SQLite connections so concurrent stage writes
  and status reads do not fail with `SQLITE_BUSY`.

### 2. Swappable service interface (`services.InquireJobService`)

Job execution sits behind a three-method interface separate from
`AnalysisService`:

```go
type InquireJobService interface {
	Start(ctx context.Context, query string, limit int, opts InquireOptions) (*InquireJob, error)
	Get(ctx context.Context, id uuid.UUID) (*InquireJob, error)
	Wait(ctx context.Context, id uuid.UUID, timeout time.Duration) (*InquireJob, error)
}
```

The default implementation, `SQLiteInquireJobService`, runs jobs in
semaphore-bounded in-process goroutines scoped to a runner lifecycle context
(never the caller's request context):

- **Fast path**: cached collections return a `completed` job immediately without
  inserting a job row or spawning a goroutine.
- **Pre-flight validation**: collection name conflicts fail synchronously in
  `Start`.
- **Cross-process visibility**: `Wait` uses in-memory channels for local jobs
  and falls back to polling SQLite when the job belongs to another process.
- **Lifecycle management**: `Close` cancels active jobs and waits for goroutines
  to exit before closing the database; `RecoverStale` marks orphaned active jobs
  from crashed processes as `failed` on startup.

Distributed or serverless hosts can supply their own queue-backed
`InquireJobService` while reusing `OpenAlexAnalysisService` in worker processes.

### 3. MCP server and tool contract (`mcp/`)

`mcp.NewServer` requires `services.InquireJobService` and adds
`WithInquireWaitTimeout(d time.Duration)` (default `10s`):

```go
func NewServer(
	collectionService services.CollectionService,
	analysisService services.AnalysisService,
	inquireJobService services.InquireJobService,
	opts ...Option,
) *sdk.Server
```

- **`inquire`** calls `Start` and, on an uncached job, calls `Wait` for up to
  the configured timeout unless `return_immediately: true` is passed. If the job
  has not finished in time, it returns `status: "pending"` or `"running"` with
  `job_id` and `stage`.
- **`inquire_status`** accepts `job_id` and optional `wait_seconds` (0–15,
  default `10`; `0` checks immediately via `Get`) and returns the same
  `InquireOutput` shape.
- When a job reaches `failed`, both tools return `IsError: true` along with the
  structured `InquireOutput` containing `status: "failed"`, `job_id`, and
  `error`.

## Alternatives Considered

- **MCP progress notifications only**: keeps a single blocking `inquire` call,
  but many MCP clients still enforce a fixed wall-clock timeout regardless of
  progress events, and HTTP hosts that create servers per request cannot rely on
  long-lived requests.
- **In-memory job map inside `*mcp.Server`**: simpler, but breaks per-request
  `mcp.NewServer` instantiation and loses visibility across restarts or
  processes.
- **Making `AnalysisService.Inquire` itself asynchronous**: would complicate the
  synchronous `bibx inquire` CLI and library API for no benefit.

## Consequences

### Positive

- **Timeout-safe MCP calls**: every `inquire` and `inquire_status` call finishes
  within a bounded window (10s default, 15s max) well below client timeouts.
- **Zero extra round-trips on fast queries**: cache hits return immediately and
  fast inquiries finish within the initial bounded wait.
- **Stateless MCP server**: `*mcp.Server` holds no job state, preserving
  per-request instantiation from ADR-003.
- **Pluggable execution**: in-process goroutines work out of the box with no
  extra dependencies, while external workers can implement `InquireJobService`.

### Negative / Trade-offs

- **Breaking `mcp.NewServer` signature**: Go library callers embedding `mcp`
  must construct and pass a `services.InquireJobService` (and call `Close` on
  shutdown).
- **Updated `inquire` output shape**: MCP clients now read `status`, `job_id`,
  and `stage` alongside `collection` and must poll `inquire_status` when an
  inquiry is still running.
- **No cross-restart job resumption**: jobs interrupted by a process crash are
  marked `failed` by `RecoverStale` and must be re-triggered by calling
  `inquire` again.
