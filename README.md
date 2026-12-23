# Stream Agents Go SDK

<p align="center">
  <a href="https://github.com/GetStream/stream-agents-go/actions/workflows/ci.yml"><img src="https://github.com/GetStream/stream-agents-go/actions/workflows/ci.yml/badge.svg" alt="CI" /></a>
  <a href="https://pkg.go.dev/github.com/GetStream/stream-agents-go"><img src="https://pkg.go.dev/badge/github.com/GetStream/stream-agents-go.svg" alt="Go Reference" /></a>
  <a href="https://go.dev"><img src="https://img.shields.io/badge/Go-1.25%2B-00ADD8" alt="Go 1.25+" /></a>
</p>

The Go SDK for [Stream Agents](https://github.com/GetStream/Agents), an open source framework for
text and voice agents.

* **Build quickly.** Build agents for support, legal, healthcare and other domains. Give your
  coding agent the Stream skills from [getstream.io/SKILL.md](https://getstream.io/SKILL.md).
* **Sovereign AI.** You are not locked in to one model, database or memory provider. Change
  to a better model when it is released, to a cheaper open model, or to your own model.
* **Performance and edge.** The backend is written in Go. The hosted version runs on an edge
  network around the world and uses WARP for fast audio.

## Quick Links

- [Quickstart](https://getstream.io/agents/docs/quickstart/?server=go-golang): build an agent and
  connect an app to it
- [Documentation](https://getstream.io/agents/docs/?server=go-golang): agents, sessions, tools,
  connectors and auth
- [Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang)
- [Examples](#more-examples)
- [Go SDK guide](https://getstream.io/agents/docs/go/?server=go-golang)
- [getstream.io/SKILL.md](https://getstream.io/SKILL.md): skills that teach Claude Code, Cursor
  or Codex to build with Stream
- [MCP server](https://getstream.io/cli/docs/mcp/): gives your coding agent access to your Stream
  apps

## Installation

```bash
go get github.com/GetStream/stream-agents-go@latest
```

After adding imports to your project, run `go mod tidy` if you are on `v0.12.0` or earlier so `go.sum` includes all subpackage dependencies.

> [!NOTE]
> If you used an earlier module path (`github.com/GetStream/Vision-Agents/sdks/go`,
> `github.com/GetStream/Agents/sdks/go` or `github.com/GetStream/agents-go`), change your imports
> to `github.com/GetStream/stream-agents-go`.

## Requirements

- Go 1.25 or later
- The API key and secret of a Stream app

## Quickstart

### 1. Set the credentials

Export the API key and secret of your Stream app:

```bash
export STREAM_API_KEY=your_api_key
export STREAM_API_SECRET=your_api_secret
```

### 2. Create an agent and open a session

Create the directory `agents/myagent` with an `agent.yaml` file:

```yaml
name: myagent
description: A support agent that answers questions about orders.
```

Put the system prompt in `agents/myagent/instructions.md`. Then create the agent, sync it and open
a session:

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

`agents.New` loads the agent from `agents/<name>` in the current directory, so run the program
from the directory that contains `agents`. `Sync` uploads that directory to Stream, and new
sessions use it.

### 3. Send a message

Ask the agent a question and print the reply as it arrives:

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

### 4. Add a tool

Tools are Go structs with the methods `Name`, `Description` and `Run`. The fields of the struct
describe the tool's arguments with the tags `json`, `schema`, `enum`, `minimum`, `maximum`,
`exclusiveMinimum`, `exclusiveMaximum`, `multipleOf`, `minLength`, `maxLength`, `minItems`,
`maxItems`, `pattern`, `format`, `title`, `default` and `example`.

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

Then add the tool to a tool group in `agent.yaml`:

```yaml
tools:
  - name: orders
    tools: [lookup_order]
```

When the model calls `lookup_order`, the SDK calls `Run` and sends the result back to the model.
`Run` executes in your service, so a tool can read your database or call your internal APIs. If
no tool group contains the tool, `Sessions.Create` fails with 400 `tool_not_configured`. See
[Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang).

### 5. Talk to the agent by voice

`Join` starts a voice session, and the agent joins a Stream call. Open the link from `MonitorURL`
in a browser to talk to the agent:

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

### 6. Create a user token

Client SDKs connect to Stream as a user, with a user token. Create the token on your backend: the
app's secret signs it, and the secret must not reach the device.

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

## More Examples

- [quickstart](examples/quickstart): the complete Quickstart program with the `lookup_order` tool.
- [text](examples/text): a text-only conversation.
- [voice](examples/voice): a voice agent on a Stream call or on a phone number.
- [dispatch](examples/dispatch): a worker that answers messages that users write in an agent
  channel.
- [caregiving](examples/caregiving): a text agent that answers from its knowledge base, remembers
  each user, and finds and books caregivers with two tools.

## What else is in the box

- **Agents as code.** Keep the agent's config, instructions, skills, knowledge and simulations in
  a directory next to your code. Review changes in pull requests, and ship them with `Sync`. See
  [Creating an agent](https://getstream.io/agents/docs/creating-an-agent/?server=go-golang).
- **Dispatch workers.** Answer the chats and phone calls that users start, from a worker on your
  own servers. The worker connects out to Stream, so you open no ports. See
  [Tool calling and dispatch](https://getstream.io/agents/docs/tool-calling-and-dispatch/?server=go-golang).
- **Conversation history.** Users come back to their conversations: list, search and resume
  them. Fork a conversation to try it again with a different model or agent. See
  [Session history and forking](https://getstream.io/agents/docs/session-history-and-forking/?server=go-golang).
- **Telephony.** Buy a phone number from code, and let the agent answer and make calls. A
  call the agent makes can hang up on or leave a message for an answering machine. Your server
  can transfer the call, and press keys on it where the vendor can (Telnyx, not Twilio). See
  [Telephony](https://getstream.io/agents/docs/telephony/?server=go-golang).
- **Model routing.** One API for LLMs, speech to text, text to speech, speech to speech, image
  generation and search. A route tries its preferred model first and fails over to the next one
  when it is down. Change the model in the config, not in the code. See
  [Routers](https://getstream.io/agents/docs/router-intro/?server=go-golang).
- **Spend limits and usage.** Cap what the organization, an app, an API key, a user or a team can
  spend in a day, a week or a month. Get the cost of every request, and a warning before credit
  runs out. See [Spend limits](https://getstream.io/agents/docs/spend-limits/?server=go-golang).
- **Per-user connections.** Let each user connect their own Linear or Google account from your
  app: your backend starts the OAuth sign-in, and the agent then acts as that user. Connect the
  company's account once for all users, or store a token or an API key for a connector without
  OAuth. See
  [User connection](https://getstream.io/agents/docs/connectors/user-connection/?server=go-golang).

## Development

See [DEVELOPMENT.md](DEVELOPMENT.md) for versioning, the generated types and the tests.

## License

Apache 2.0. See [LICENSE](LICENSE).
