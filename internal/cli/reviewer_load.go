// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newReviewerLoadCmd aggregates review load by user. Approximation note:
// Github reviews are not currently synced separately, so we count
// data.requested_reviewers entries on PRs as a proxy for review requests.
// pulls_pending counts requested-reviewer entries on open PRs.
func newReviewerLoadCmd(flags *rootFlags) *cobra.Command {
	var org string
	var since string

	cmd := &cobra.Command{
		Use:   "reviewer-load",
		Short: "Per-user review load (requested, pending) over a window",
		Long: `Aggregates review requests per user from synced PRs. Approximate:
counts data.requested_reviewers entries since the given window.`,
		Example: `  github-pp-cli reviewer-load --org acme
  github-pp-cli reviewer-load --since 30d --json`,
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

			type row struct {
				User             string `json:"user"`
				ReviewsRequested int    `json:"reviews_requested"`
				PRsPending       int    `json:"prs_pending"`
				PRsOpen          int    `json:"prs_open"`
			}

			q := `
SELECT json_extract(rev.value,'$.login') AS login,
       SUM(1) AS reviews_requested,
       SUM(CASE WHEN json_extract(p.data,'$.state') = 'open' THEN 1 ELSE 0 END) AS prs_pending,
       SUM(CASE WHEN json_extract(p.data,'$.state') = 'open' THEN 1 ELSE 0 END) AS prs_open
FROM resources p, json_each(COALESCE(json_extract(p.data,'$.requested_reviewers'),'[]')) rev
WHERE p.resource_type = 'pulls'
  AND COALESCE(json_extract(p.data,'$.created_at'),'') > ?
  AND json_extract(rev.value,'$.login') IS NOT NULL
`
			params := []any{cutoff}
			if org != "" {
				q += " AND COALESCE(json_extract(p.data,'$.base.repo.full_name'),'') LIKE ?"
				params = append(params, org+"/%")
			}
			q += `
GROUP BY login
ORDER BY reviews_requested DESC`

			out := []row{}
			rows, err := db.DB().QueryContext(cmd.Context(), q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()
			for rows.Next() {
				var r row
				if err := rows.Scan(&r.User, &r.ReviewsRequested, &r.PRsPending, &r.PRsOpen); err != nil {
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
	cmd.Flags().StringVar(&org, "org", "", "Filter to a specific org")
	cmd.Flags().StringVar(&since, "since", "30d", "Lookback window (e.g. 7d, 30d)")
	return cmd
}
