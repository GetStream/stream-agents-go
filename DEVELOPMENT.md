# Development

## Versioning

A release is a tag `vX.Y.Z` on this repository's `main` branch, which `go get` reads directly.
While the version is `0.x`, a minor version may change a signature; a patch only fixes. A
version found broken after release is retracted in `go.mod` and followed by the next patch,
never replaced.

Earlier versions were published as `github.com/GetStream/Vision-Agents/sdks/go`,
`github.com/GetStream/Agents/sdks/go` and `github.com/GetStream/agents-go`. To move from one of
them, change each import to `github.com/GetStream/stream-agents-go`.

## Generated types

`acceleration/` is generated from the router's OpenAPI spec. Import it as
`github.com/GetStream/stream-agents-go/acceleration`; it ships in this module, so
`go get` needs nothing more. Its types are this SDK's models:
`Session`, `AgentConfig`, `SttOptions` and the rest appear in signatures, and you build and read
them like any struct. Its operation methods (`CreateSessionWithResponse` and the rest) are not
the SDK's API. They are regenerated as the router changes and carry no compatibility promise.
The types follow the spec: a field the router adds is added in the next version, and one it
renames or removes is a breaking change the changelog names.
`stream.Backend.Client()` and `agents.Agent.Client()` hand out the generated client for an
operation this SDK has no method for yet; prefer a method of `client`, `agents` or `stream`
wherever one exists.

## Tests

```bash
go test -race ./...
```

No mocks. The client and the socket are tested against an `httptest.Server` and a real
`gorilla/websocket` upgrader, and the schema reflection and the directory loader against
what they are given.

`e2e_test.go` drives a running router instead of a stand-in for one, so it is behind a tag.
Start Postgres, Redis and the router from a checkout of `GetStream/Agents`, as its
[acceleration/README.md](https://github.com/GetStream/Agents/blob/main/acceleration/README.md) describes, then:

```bash
STREAM_ACCELERATION_URL=http://localhost:8080 \
STREAM_ACCELERATION_CUSTOMER_ID=e2e \
go test -tags e2e -v .
```

Anything the deployment cannot do is skipped rather than failed: a router with no knowledge
provider is a valid router, and so is one with no telephony. `E2E_REQUIRED=1` fails every one of
those skips instead, which is how a release is checked. Its models are real, so a run costs
money; `e2e_test.go`'s package comment names the release's smoke set.
