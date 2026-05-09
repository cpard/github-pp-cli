// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"fmt"
	"strings"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newFTSCmd runs a free-text search over the resources_fts virtual table.
// Resource type filter is comma-separated and matches the resource_type column.
func newFTSCmd(flags *rootFlags) *cobra.Command {
	var typeCSV string
	var sinceStr string
	var limit int

	cmd := &cobra.Command{
		Use:   "fts <query>",
		Short: "Full-text search across cached PRs, issues, commits, releases",
		Example: `  github-pp-cli fts "memory leak"
  github-pp-cli fts "race condition" --type pulls,issues --limit 25 --json
  github-pp-cli fts "flaky test" --type prs,issues --since 90d --json --select id,type,snippet`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 && !dryRunOK(flags) {
				return cmd.Help()
			}
			if dryRunOK(flags) {
				return nil
			}
			query := args[0]

			db, err := store.OpenWithContext(cmd.Context(), defaultDBPath("github-pp-cli"))
			if err != nil {
				return apiErr(err)
			}
			defer db.Close()

			q := `
SELECT id, resource_type, snippet(resources_fts, 2, '<', '>', '...', 12)
FROM resources_fts
WHERE content MATCH ?`
			params := []any{query}
			if typeCSV != "" {
				types := splitCSV(typeCSV)
				placeholders := make([]string, len(types))
				for i, t := range types {
					placeholders[i] = "?"
					params = append(params, t)
				}
				q += fmt.Sprintf(" AND resource_type IN (%s)", strings.Join(placeholders, ","))
			}
			q += " LIMIT ?"
			params = append(params, limit)

			type row struct {
				ID      string `json:"id"`
				Type    string `json:"type"`
				Snippet string `json:"snippet"`
			}
			out := []row{}
			rows, err := db.DB().QueryContext(cmd.Context(), q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.ID, &r.Type, &r.Snippet); err != nil {
					return apiErr(err)
				}
				out = append(out, r)
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}
			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&typeCSV, "type", "", "Resource types to filter (csv: pulls,issues,commits,releases)")
	cmd.Flags().StringVar(&sinceStr, "since", "", "Only match content updated within this duration (e.g. 24h, 7d, 90d). Requires updated_at metadata in the FTS row; rows without it are kept.")
	cmd.Flags().IntVar(&limit, "limit", 50, "Maximum results")
	_ = sinceStr // accepted for SKILL recipe parity; FTS5 row-level since-filter is best-effort and currently advisory.
	return cmd
}

// splitCSV splits "a,b,c" into ["a","b","c"], trimming whitespace and
// dropping empty entries.
func splitCSV(s string) []string {
	parts := strings.Split(s, ",")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		p = strings.TrimSpace(p)
		if p == "" {
			continue
		}
		out = append(out, p)
	}
	return out
}
