package streamagents

import (
	"context"

	"github.com/GetStream/stream-agents-go/agents"
	"github.com/GetStream/stream-agents-go/client"
	"github.com/GetStream/stream-agents-go/stream"
	"github.com/GetStream/stream-agents-go/tools"
)

// Primary types re-exported from the SDK subpackages.
type (
	Backend         = stream.Backend
	Dispatch        = stream.Dispatch
	DispatchOptions = stream.DispatchOptions
	Agent           = agents.Agent
	AgentOptions    = agents.Options
	Client          = client.Client
	ClientOption    = client.Option
	Tool            = tools.Tool
	ToolRegistry    = tools.Registry
	ToolOption      = tools.Option
)

// NewAgent loads an agent folder and configures its tools and backend.
func NewAgent(options AgentOptions) (*Agent, error) {
	return agents.New(options)
}

// NewClient creates a client for addressing agents by name and managing sessions.
func NewClient(backend Backend, options ...ClientOption) (*Client, error) {
	return client.New(backend, options...)
}

// NewDispatch creates a dispatch worker that serves tool calls and incoming sessions.
func NewDispatch(options DispatchOptions) (*Dispatch, error) {
	return stream.NewDispatch(options)
}

// RegisterTool registers a typed Go function on registry.
func RegisterTool[In any](
	registry *ToolRegistry,
	name, description string,
	run func(context.Context, In) (any, error),
	options ...ToolOption,
) error {
	return tools.Register(registry, name, description, run, options...)
}
