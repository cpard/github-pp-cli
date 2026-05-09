// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import "github.com/spf13/cobra"

// newPRGroupCmd is the `pr` parent command. It hosts the hand-built novel
// commands that reason about pull requests across the local store and live
// API (currently `ship-check`). The spec-derived per-endpoint commands for
// pulls live under `pulls` (the resource name from the spec); this command
// preserves the agent-facing `pr <verb>` shape that the absorb manifest
// promised without duplicating the spec-derived surface.
func newPRGroupCmd(flags *rootFlags) *cobra.Command {
	// No mcp:hidden on the parent: cobratree's walker skips children of
	// hidden parents, which previously masked `pr ship-check` from the MCP
	// surface. The parent has no RunE so cobratree's classify+walker skips
	// it as a tool while still recursing into children.
	cmd := &cobra.Command{
		Use:   "pr",
		Short: "Pull request workflows that combine the API + local store",
		Long: `pr hosts hand-built workflows over pull requests.

For per-endpoint operations (list, view, create, merge, etc.) see the
spec-derived 'pulls' command tree.`,
	}
	cmd.AddCommand(newPRShipCheckCmd(flags))
	return cmd
}
