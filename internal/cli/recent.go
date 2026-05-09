// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"fmt"
	"time"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newRecentCmd surfaces cross-entity activity since a watermark from the local store.
// Reads pulls, repos_issues, releases, and repos_actions. Returns an empty array
// when the store has not been synced yet.
func newRecentCmd(flags *rootFlags) *cobra.Command {
	var since string
	var org string
	var repo string
	var limit int

	cmd := &cobra.Command{
		Use:   "recent",
		Short: "Cross-entity recent activity (PRs, issues, releases, runs) since a watermark",
		Long: `Surface PRs merged, issues closed, releases cut, and workflow runs failed
since a watermark, across every synced repo. Reads from the local store.`,
		Example: `  github-pp-cli recent --since 24h
  github-pp-cli recent --since 7d --org acme --json`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				return nil
			}
			cutoff, err := computeSince(since)
			if err != nil {
				return usageErr(err)
			}
			db, err := store.OpenWithContext(cmd.Context(), defaultDBPath("github-pp-cli"))
			if err != nil {
				return apiErr(err)
			}
			defer db.Close()

			type item struct {
				Kind      string `json:"kind"`
				Repo      string `json:"repo"`
				Number    int64  `json:"number,omitempty"`
				Title     string `json:"title"`
				Actor     string `json:"actor"`
				UpdatedAt string `json:"updated_at"`
			}

			ctx := cmd.Context()
			out := []item{}

			// Reads from the generic resources table — that's where live-fetch
			// caching lands today (see data_source.go:writeThroughCache). Typed
			// table fallback would also work once the sync engine wires
			// repos→pulls/issues/releases parent-dependent walks.
			query := `
SELECT * FROM (
  SELECT 'pr' AS kind,
         COALESCE(json_extract(data,'$.base.repo.full_name'),'') AS repo,
         CAST(COALESCE(json_extract(data,'$.number'),0) AS INTEGER) AS number,
         COALESCE(json_extract(data,'$.title'),'') AS title,
         COALESCE(json_extract(data,'$.user.login'),'') AS actor,
         COALESCE(json_extract(data,'$.updated_at'),'') AS updated_at
  FROM resources
  WHERE resource_type='pulls'
    AND COALESCE(json_extract(data,'$.updated_at'),'') > ?
  UNION ALL
  SELECT 'issue',
         COALESCE(json_extract(data,'$.repository.full_name'),''),
         CAST(COALESCE(json_extract(data,'$.number'),0) AS INTEGER),
         COALESCE(json_extract(data,'$.title'),''),
         COALESCE(json_extract(data,'$.user.login'),''),
         COALESCE(json_extract(data,'$.updated_at'),'')
  FROM resources
  WHERE resource_type='issues'
    AND COALESCE(json_extract(data,'$.updated_at'),'') > ?
  UNION ALL
  SELECT 'release', '', 0,
         COALESCE(json_extract(data,'$.name'), json_extract(data,'$.tag_name'),''),
         COALESCE(json_extract(data,'$.author.login'),''),
         COALESCE(json_extract(data,'$.published_at'), json_extract(data,'$.created_at'),'')
  FROM resources
  WHERE resource_type='releases'
    AND COALESCE(json_extract(data,'$.published_at'), json_extract(data,'$.created_at'),'') > ?
  UNION ALL
  SELECT 'event',
         COALESCE(json_extract(data,'$.repo.name'),''),
         0,
         COALESCE(json_extract(data,'$.type'),''),
         COALESCE(json_extract(data,'$.actor.login'),''),
         COALESCE(json_extract(data,'$.created_at'),'')
  FROM resources
  WHERE resource_type IN ('events','received_events')
    AND COALESCE(json_extract(data,'$.created_at'),'') > ?
) AS combined
%s
ORDER BY updated_at DESC
LIMIT ?
`
			where := ""
			params := []any{cutoff, cutoff, cutoff, cutoff}
			if repo != "" {
				where = "WHERE repo = ?"
				params = append(params, repo)
			} else if org != "" {
				where = "WHERE repo LIKE ?"
				params = append(params, org+"/%")
			}
			final := fmt.Sprintf(query, where)
			params = append(params, limit)

			rows, err := db.DB().QueryContext(ctx, final, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()
			for rows.Next() {
				var it item
				if err := rows.Scan(&it.Kind, &it.Repo, &it.Number, &it.Title, &it.Actor, &it.UpdatedAt); err != nil {
					return apiErr(err)
				}
				out = append(out, it)
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}
			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "Lookback duration (e.g. 24h, 7d, 30d)")
	cmd.Flags().StringVar(&org, "org", "", "Filter to a specific org")
	cmd.Flags().StringVar(&repo, "repo", "", "Filter to a specific repo (owner/name)")
	cmd.Flags().IntVar(&limit, "limit", 100, "Maximum rows to return")
	return cmd
}

// computeSince parses durations like "24h", "7d", "30d" and returns an
// RFC3339 cutoff timestamp suitable for string comparison against
// ISO-8601 fields stored in the JSON.
func computeSince(s string) (string, error) {
	if s == "" {
		return time.Now().Add(-7 * 24 * time.Hour).UTC().Format(time.RFC3339), nil
	}
	// Accept "<n>d"
	if l := len(s); l > 1 && s[l-1] == 'd' {
		var n int
		if _, err := fmt.Sscanf(s, "%dd", &n); err != nil {
			return "", fmt.Errorf("invalid --since %q: %w", s, err)
		}
		return time.Now().Add(-time.Duration(n) * 24 * time.Hour).UTC().Format(time.RFC3339), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return "", fmt.Errorf("invalid --since %q: %w", s, err)
	}
	return time.Now().Add(-d).UTC().Format(time.RFC3339), nil
}
