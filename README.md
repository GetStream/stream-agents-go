# Stream Agents Go SDK

<p align="center">
  <a href="https://github.com/GetStream/stream-agents-go/actions/workflows/ci.yml"><img src="https://github.com/GetStream/stream-agents-go/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://pkg.go.dev/github.com/GetStream/stream-agents-go"><img src="https://pkg.go.dev/badge/github.com/GetStream/stream-agents-go.svg" alt="Go Reference" /></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.24%2B-00ADD8" alt="Go 1.24+" /></a>
</p>

Go SDK for the open source [Stream Agents framework](https://github.com/GetStream/Agents).

* **Build quickly.** Build text and voice agents for support, legal, healthcare and more. Get
  the skills at [getstream.io/SKILL.md](https://getstream.io/SKILL.md).
* **Sovereign AI.** You are not locked in to one model, persistence layer or memory. Change to a
  better model when one comes out, or to a cheaper open model, or to your own.
* **Performance and edge.** The backend is fast and is written in Go. The hosted version runs on
  an edge network around the world. WARP gives fast audio.

## Quick Links

- [Quickstart](https://getstream.io/agents/docs/quickstart/?server=go-golang): build an agent and
  connect an app to it
- [Documentation](https://getstream.io/agents/docs/?server=go-golang): agents, sessions, tools,
  connectors and auth
- [Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang)
- [Examples](examples): `quickstart`, `text`, `voice`, `dispatch`, `caregiving`
- [API reference](https://pkg.go.dev/github.com/GetStream/stream-agents-go) on pkg.go.dev
- [getstream.io/SKILL.md](https://getstream.io/SKILL.md): skills for Claude Code, Cursor or Codex
  to build with Stream
- [MCP server](https://getstream.io/cli/docs/mcp/): gives your coding agent access to your Stream
  apps

## Installation

```bash
go get github.com/GetStream/stream-agents-go@latest
```

Earlier versions were published as `github.com/GetStream/Vision-Agents/sdks/go`,
`github.com/GetStream/Agents/sdks/go` and `github.com/GetStream/agents-go`. To move from one of
them, change each import path to `github.com/GetStream/stream-agents-go`.

## Requirements

Go 1.24 or later, and the API key and secret of a Stream app.

## Quickstart

### 1. Set the credentials

```bash
export STREAM_API_KEY=your_api_key
export STREAM_API_SECRET=your_api_secret
```

### 2. Create an agent and open a session

An agent is a directory. `agents/myagent/agent.yaml` contains its name:

```yaml
name: myagent
description: A support agent that answers questions about orders.
```

`agents/myagent/instructions.md` contains the system prompt. `agents.New` reads the directory that
has the agent's name:

```go
agent, err := agents.New(agents.Options{Name: "myagent"})
if err != nil {
	log.Fatal(err)
}
if _, err := agent.Sync(ctx); err != nil {
	log.Fatal(err)
}

session, err := agent.Sessions.Create(ctx, agents.SessionOptions{})
if err != nil {
	log.Fatal(err)
}
defer session.Close(ctx)
```

`Sync` stores the directory in the backend, and the session runs on it.

### 3. Send a message with `Responses.Create`

`Responses.Create` sends a message in writing. `session.Events()` returns the reply while it streams:

```go
if _, err := session.Responses.Create(ctx, "Where is order 1042?"); err != nil {
	log.Fatal(err)
}
for event := range session.Events() {
	if event.Kind == "response_delta" {
		fmt.Print(event.Text)
	}
	if event.Kind == "responded" && !event.PendingWork {
		fmt.Println()
		break
	}
}
```

### 4. Run tools in your process

A tool is a Go type. Its `json` and `schema` tags define the JSON Schema of the arguments that the
model gets:

```go
type LookupOrder struct {
	OrderID string `json:"order_id" schema:"the order number, e.g. 1042"`
}

func (LookupOrder) Name() string        { return "lookup_order" }
func (LookupOrder) Description() string { return "Look up an order by its number" }
func (l LookupOrder) Run(ctx context.Context) (any, error) {
	return fmt.Sprintf("Order %s shipped yesterday.", l.OrderID), nil
}

// This replaces the agents.New call from step 2.
agent, err := agents.New(agents.Options{
	Name:  "myagent",
	Tools: []tools.Tool{LookupOrder{}},
})
```

In `agent.yaml`, put the tool in a tool group:

```yaml
tools:
  - name: orders
    tools: [lookup_order]
```

The model requests `lookup_order` over the session's socket. The function runs in your process,
and the result goes back to the model. If no tool group includes the tool, the router rejects the
request to open the session (400 `tool_not_configured`). See
[Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang).

### 5. Put the agent on a call

```go
call, err := agent.Join(ctx)
if err != nil {
	log.Fatal(err)
}
defer call.Close(ctx)

url, err := call.MonitorURL()
if err != nil {
	log.Fatal(err)
}
fmt.Println(url)
```

`MonitorURL` returns a link. Open it in a browser to talk to the agent.

### 6. Give a user's device a token

```go
api, err := client.New(stream.Backend{})
if err != nil {
	log.Fatal(err)
}
token, err := api.CreateUserToken("user-42", client.UserTokenOptions{})
if err != nil {
	log.Fatal(err)
}
fmt.Println(token)
```

A client SDK uses this token to act for one user. A backend signs the token with the app's secret,
so only a backend can make it.

## More Examples

- [quickstart](examples/quickstart): the Quickstart as one program, with the `lookup_order`
  tool.
- [text](examples/text): a conversation in writing, with no call.
- [voice](examples/voice): a spoken conversation on a Stream call, or on the phone.
- [dispatch](examples/dispatch): a worker that waits for messages to an agent and answers them.
- [caregiving](examples/caregiving): a text agent that answers from its knowledge base,
  remembers each user, and finds and books caregivers with two tools.

## What else is in the box

- **Dispatch workers.** `agents.NewDispatch` makes a worker that waits for the conversations and
  calls that the router sends to it. See
  [Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang).
- **Phone numbers.** `PurchaseAnyNumber` buys a number, `WaitForCall` answers a call, and
  `StartCall` starts a call. See [Telephony](https://getstream.io/agents/docs/telephony/?server=go-golang).
- **Conversation history and forks.** `api.Agent(name).Sessions.Query` and `.Search` find old
  conversations. `Resume` continues a conversation, and `Fork` starts a new conversation from it. See
  [Session history and forking](https://getstream.io/agents/docs/session-history-and-forking/?server=go-golang).
- **An agent as a directory.** An agent is a directory with `agent.yaml`, instructions, skills,
  knowledge and simulations. `Sync` stores the directory in the backend. See
  [Creating an agent](https://getstream.io/agents/docs/creating-an-agent/?server=go-golang).
- **One modality at a time.** `stream.NewClient` and `Router` give speech to text, text to speech
  and search without an agent. See
  [Routers](https://getstream.io/agents/docs/router-intro/?server=go-golang).
- **Spend limits and usage.** `api.SpendLimits()` sets limits. `client.WithUsage` reports the
  cost of each request. `client.WithBalanceWarning` reports when credit is low. See
  [Spend limits](https://getstream.io/agents/docs/spend-limits/?server=go-golang).
- **A user's own accounts.** `api.Connections()` connects a user's account at a connector, such as
  Linear, for the agent's tools. See
  [User connection](https://getstream.io/agents/docs/connectors/user-connection/?server=go-golang).
- **Router errors.** When the router rejects a request, the error is a `*stream.RouterError`. It
  has the `Status`, the `Code` and the `RequestID`. Give the `RequestID` to support. See
  [API errors](https://getstream.io/agents/docs/api/errors/?server=go-golang).

## Development

Versioning, the generated types and the tests are in [DEVELOPMENT.md](DEVELOPMENT.md).

## License

Apache 2.0. See [LICENSE](LICENSE).
