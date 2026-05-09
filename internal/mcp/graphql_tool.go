// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

// Hand-authored extension to the generated MCP surface. GitHub's OpenAPI 3.0
// spec doesn't declare /graphql as an operation, so the code-orchestration
// catalog walker skipped it. This file adds a dedicated github_graphql tool
// matching the surface that github/github-mcp-server provides — agents using
// our MCP can reach Projects v2, Discussions v2, and other GraphQL-only
// surfaces without falling back to a shell-out.
//
// The durable fix is generator-side (catalog every spec's /graphql endpoint,
// or emit a graphql tool when info.description signals one). Filed for retro.

package mcp

import (
	"context"

	mcplib "github.com/mark3labs/mcp-go/mcp"
	"github.com/mark3labs/mcp-go/server"
)

// RegisterGraphQLTool adds a third tool to the code-orchestration surface:
// github_graphql, which POSTs an arbitrary GraphQL query (with optional
// variables) to /graphql and returns the response verbatim. Mirrors the
// github/github-mcp-server "graphql" tool.
func RegisterGraphQLTool(s *server.MCPServer) {
	s.AddTool(
		mcplib.NewTool("github_graphql",
			mcplib.WithDescription("Run a GraphQL query against GitHub's /graphql endpoint. Use this for Projects v2, Discussions v2, and other surfaces not exposed in the REST OpenAPI catalog. Pass `query` as a string and optional `variables` as a JSON object. Returns the raw GraphQL response (including `data` and `errors` keys when present)."),
			mcplib.WithString("query", mcplib.Required(), mcplib.Description("The GraphQL query or mutation to execute.")),
			mcplib.WithObject("variables", mcplib.Description("Variables for the query (optional JSON object).")),
			mcplib.WithReadOnlyHintAnnotation(false), // queries are read-only but mutations exist
			mcplib.WithDestructiveHintAnnotation(false),
			mcplib.WithOpenWorldHintAnnotation(true),
		),
		handleGraphQL,
	)
}

func handleGraphQL(ctx context.Context, req mcplib.CallToolRequest) (*mcplib.CallToolResult, error) {
	args := req.GetArguments()
	query, ok := args["query"].(string)
	if !ok || query == "" {
		return mcplib.NewToolResultError("query is required (a non-empty GraphQL query string)"), nil
	}

	body := map[string]any{"query": query}
	if vars, ok := args["variables"].(map[string]any); ok && len(vars) > 0 {
		body["variables"] = vars
	}

	c, err := newMCPClient()
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}

	// Pass the typed map; client.Post takes `any` and marshals once.
	// Pre-marshaling to []byte triggers double-encoding (base64 string body).
	data, _, err := c.Post("/graphql", body)
	if err != nil {
		return mcplib.NewToolResultError(err.Error()), nil
	}
	return mcplib.NewToolResultText(string(data)), nil
}
