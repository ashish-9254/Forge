package store

import (
	"context"
	"maps"

	"tracker/auth"
)

// markVia notes on a timeline entry that a person acted through MCP. A person's token only has
// scopes when it was exchanged for a personal access token; an agent's has scopes but no roles.
func markVia(ctx context.Context, data map[string]any) map[string]any {
	caller, ok := auth.CallerFrom(ctx)
	if !ok || caller.Scopes == nil || len(caller.Roles) == 0 {
		return data
	}
	marked := maps.Clone(data)
	marked["via"] = "mcp"
	return marked
}
