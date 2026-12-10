# DB model and state testing

The models and repositories in `internal/store`, tested against a real Postgres and Redis: rows in, rows and aggregates out. How the layer is built is in the `go` skill's `store.md`.

## Rules

- Put a test next to the file it tests: `session.go` is tested in `session_test.go`.
- Every integration test is a method on the one `StoreSuite` (`store_test.go`), so the schema is migrated once and every file shares its helpers.
- Assert on what a method returns, never on the SQL it ran. Reach for `s.global` or `s.shard` only to set up a state the repositories cannot make, such as backdating `updated_at`.
- Pin time to `s.base`, the start of a fixed hour, so hourly and daily buckets fall where the test expects.

## The store suite

`SetupSuite` clones a pre-migrated, dirty-tracked database template (`storetest.DirtyTrackedDatabase` / `storetest.FreshShardedDatabases`) in ~15ms instead of dropping schemas and re-running migrations on every suite. Template creation runs once per schema hash under a Postgres advisory lock, refuses any database name that does not end in `_test`, and caps connection pools (`MaxOpenConns`, `MaxLockConns`) with `MaxIdleConns == MaxOpenConns` so parallel packages stay within Postgres's `max_connections` without TCP socket churn.

`SetupTest` calls `storetest.Clean` (which deletes only tables recorded in `_test_meta.dirty` since the previous test) and unlinks only keys under the suite's unique Redis DB 0 `KeyPrefix` (`store.Redis.KeyPrefix`). Never use `FLUSHDB`/`FLUSHALL` or non-zero Redis DB numbers.

`ShardedStoreSuite` runs every test again with the shared tables in one database, this shard's (`here`) in another and a second shard's router beside it (`s.other`, shard `there`). Neither opens the other's database. A row written through `s.other` is not read through `s.store`: a test of a cross-region page ships it first (`ShipIndex`, `ShipStats`) and reads the global copy, or runs the shard job, and one about the shard itself asserts the other's row is absent.

## Reusable suites & immutable seed data (`storetest`)

Store-backed integration tests outside `internal/store` (and new suites inside it) should embed one of the reusable suites in `internal/store/storetest` and launch it with `storetest.RunParallel`:

- `storetest.Suite`: isolated dirty-tracked Postgres DB, capped pools (`MaxOpenConns: 5`, `MaxLockConns: 4`), and prefix-isolated Redis on DB 0 with automatic `SetupTest` cleanup.
- `storetest.SeededSuite`: same as `Suite`, cloned from a pre-seeded template (`storetest.SeededDatabase`) containing immutable baseline records (`Org`, `OtherOrg`, `App`, `OtherApp`, `VoiceAgent`, `TextAgent`, `User`, `OtherUser`) accessed via `s.Seed()`. Postgres `BEFORE UPDATE/DELETE/TRUNCATE` triggers reject any attempt to mutate or delete a seed row; tests attach their own child rows to `s.Seed().App` or read the seed rows directly (read-only tests leave `_test_meta.dirty` empty so cleanup executes zero deletes).
- `storetest.ShardedSuite`: isolated dirty-tracked global + `"here"` + `"there"` (`s.Other`) databases with capped pools and prefix-isolated Redis.

```go
type MySuite struct {
	storetest.SeededSuite
}

func TestMySuite(t *testing.T) {
	storetest.RunParallel(t, "my_suite", 4, func() *MySuite { return new(MySuite) })
}

func (s *MySuite) TestReadsSeededAppAndCleansChildRows() {
	seed := s.Seed()
	// Read seed.App / seed.VoiceAgent directly, or attach test-owned rows to seed.App.ID.
	// Never UPDATE or DELETE seed rows — Postgres triggers refuse it.
}
```

## Helpers

A helper makes one row, defaulting the fields a test does not care about, and takes a function to change the ones it does:

```go
func (s *StoreSuite) TestSavingASessionTwiceIsOneConversation() {
	s.opened("one", "app", s.base, func(session *AgentSession) { session.Title = "first" })
	s.opened("one", "app", s.base, func(session *AgentSession) { session.Title = "renamed" })

	found, err := s.store.Sessions.Get(s.ctx, "app", "one")
	s.Require().NoError(err)
	s.Equal("renamed", found.Title)
}
```

`opened` (sessions, in `session_test.go`) and `record` (requests, in `store_test.go`) are the ones to copy.

## Scoping

Every query that takes a customer gets a test that another customer's rows are invisible to it, both fetched by id and listed (`TestASessionIsOnlyItsOwnCustomers`).

## Validation

Each model's `Validate` gets a table test in `<file>_unit_test.go` naming the field each bad row is refused for, and one suite test that `Insert` of an invalid row returns a `*ValidationError` and writes nothing.

## Budgets

A state method's cost is part of its behaviour, so its test pins it:

```go
queries := s.countQueries(func() {
	_, err := s.store.Sessions.Select(s.ctx, "app", SessionFilter{Limit: 20})
	s.Require().NoError(err)
})
s.Equal(1, queries)
```

`s.countRedis` does the same for Redis round trips (a `DoMulti` is one). Seed more rows than one page before counting, so a query per row shows up. `store_explain_test.go` seeds a few thousand rows and asserts the plan of each hot query uses an index.

## Without Postgres

Logic decided before any SQL runs, such as validation or which query a call picks, goes in `<file>_unit_test.go` with no build tag and plain `require`: see `session_unit_test.go`.

## Run

```bash
cd acceleration
go test ./internal/store                    # unit
go test -tags integration -run TestStoreSuite ./internal/store
go test -tags integration -run '^$' -bench . ./internal/store   # benchmarks
```

The DSNs come from `internal/config/testing.yaml`; see the `parallel-agents` skill for running beside other agents.
