// Package streamagents is the root of the Go SDK for Stream Agents.
//
// It re-exports the primary constructors and types from the SDK's subpackages so callers can
// start from the module root or import the subpackages directly:
//
//   - agents/: an agent spelled out in code, its sync, tools, phone and dispatch workers
//   - client/: agents addressed by name and their conversations
//   - stream/: the backend, the pipeline, sockets and the routers
//   - tools/: the function registry and JSON Schema validation
//   - edge/: Stream Video calls and monitor links
//
// The generated client in acceleration/ is built from api/openapi.yaml, a copy of the router's
// acceleration/api/openapi.yaml in GetStream/Agents. Its output is committed, so installing
// this module needs no code generation. Its types are the SDK's models. Its
// operation methods are not the SDK's API and carry no compatibility promise.
//
// A backend mints a token for one user's device with client.Client.CreateUserToken, or
// UserToken on a resolved stream.Backend without a client.
//
// The generator runs as a pinned `go run` rather than a `tool` directive in go.mod: a tool's
// dependencies are requirements of this module, so every program importing it would inherit
// them, and their minimum Go version with them.
package streamagents

//go:generate go run github.com/oapi-codegen/oapi-codegen/v2/cmd/oapi-codegen@v2.8.0 -config api/oapi-codegen.yaml api/openapi.yaml
