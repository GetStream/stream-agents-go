# AGENTS.md

The Go SDK for Stream's agents backend, module `github.com/GetStream/stream-agents-go`. The
router and its API live in [GetStream/Agents](https://github.com/GetStream/Agents).

Before you change the SDK, read the `sdk-go` skill (`.claude/skills/sdk-go/SKILL.md`): layout,
the generated client, errors and retries, tests and releases.

## Go

For any change to Go code or Go tests, use the `go` skill (`.claude/skills/go/SKILL.md`) first,
and the `go-testing` skill (`.claude/skills/go-testing/SKILL.md`) for a test. Both are copies of
the skills in GetStream/Agents, so parts of them are about the router.

```bash
go test -race ./...
go vet ./... && go vet -tags e2e .
go generate ./...   # after a new api/openapi.yaml
```

## The spec

`api/openapi.yaml` is a copy of `acceleration/api/openapi.yaml` in GetStream/Agents. Never edit
it by hand, and never edit `acceleration/generated.go`. Run `scripts/update-spec <tag>` with a
router tag (`accelerate-vX.Y.Z`). The script writes `api/openapi.yaml` and `.spec-version` (the
tag and its commit), and regenerates the client. Commit all three files.

## Testing

- Never mock. Each package has its own stand-in router (see the `sdk-go` skill).
- Test behavior, not calling a path. Assert on outputs and state.
- Every new test catches a defect you can name. If a plausible broken implementation still
  passes, fix the test or drop it.
- A regression test fails before the fix; if you could not check that, say why.
- Never weaken or delete a meaningful test to get green.
- Wait for async state with a deadline, not a sleep.

## Code style

- Smallest possible diff. Prefer deleting code over adding it.
- Match the style and abstraction level of surrounding code.
- Fix root causes, not symptoms.
- Background work, queues, retries and caches need an owner, a bound and a shutdown.
- Never invent results or say a check passed that you did not run.
