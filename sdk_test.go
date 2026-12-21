package streamagents_test

import (
	"context"
	"os/exec"
	"slices"
	"strings"
	"testing"

	streamagents "github.com/GetStream/stream-agents-go"
)

func TestRootEntrypoints(t *testing.T) {
	t.Parallel()

	api, err := streamagents.NewClient(streamagents.Backend{
		APIKey:    "test-key",
		APISecret: "test-secret",
	})
	if err != nil {
		t.Fatalf("NewClient: %v", err)
	}

	type input struct {
		City string `json:"city"`
	}
	err = streamagents.RegisterTool(api.Tools(), "weather", "Look up weather", func(_ context.Context, in input) (any, error) {
		return in.City, nil
	})
	if err != nil {
		t.Fatalf("RegisterTool: %v", err)
	}

	if _, err := streamagents.NewDispatch(streamagents.DispatchOptions{Backend: api.Backend()}); err != nil {
		t.Fatalf("NewDispatch: %v", err)
	}
}

// Keeping the core subpackages in the root package's dependency graph ensures that
// `go get github.com/GetStream/stream-agents-go@latest` records every transitive go.sum entry
// needed when a fresh consumer later imports subpackages under default -mod=readonly.
func TestRootImportsAllCoreSubpackages(t *testing.T) {
	t.Parallel()

	out, err := exec.CommandContext(t.Context(), "go", "list", "-f", "{{range .Deps}}{{println .}}{{end}}", ".").Output()
	if err != nil {
		t.Fatalf("go list -f deps: %v", err)
	}
	deps := strings.Split(strings.TrimSpace(string(out)), "\n")

	want := []string{
		"github.com/GetStream/stream-agents-go/acceleration",
		"github.com/GetStream/stream-agents-go/agents",
		"github.com/GetStream/stream-agents-go/client",
		"github.com/GetStream/stream-agents-go/edge",
		"github.com/GetStream/stream-agents-go/stream",
		"github.com/GetStream/stream-agents-go/tools",
	}
	for _, pkg := range want {
		if !slices.Contains(deps, pkg) {
			t.Errorf("root package does not transitively depend on %s", pkg)
		}
	}
}
