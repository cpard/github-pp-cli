// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"database/sql"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newFlakeRankCmd ranks workflow jobs by pass rate over a window.
// Reads repos_actions (workflow runs) and computes per-job success rate,
// mean duration in seconds, and timestamp of the most recent failure.
func newFlakeRankCmd(flags *rootFlags) *cobra.Command {
	var workflow, repo, since string
	var limit int

	cmd := &cobra.Command{
		Use:   "flake-rank",
		Short: "Rank workflow jobs by failure rate over a window",
		Example: `  github-pp-cli flake-rank --since 30d
  github-pp-cli flake-rank --workflow ci.yml --repo acme/web --json`,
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
				Job           string  `json:"job"`
				SuccessRate   float64 `json:"success_rate"`
				MeanDurationS float64 `json:"mean_duration_s"`
				LastFailure   string  `json:"last_failure,omitempty"`
				TotalRuns     int     `json:"total_runs"`
			}

			q := `
SELECT COALESCE(json_extract(data,'$.name'),'') AS job,
       AVG(CASE WHEN json_extract(data,'$.conclusion') = 'success' THEN 1.0 ELSE 0.0 END) AS success_rate,
       AVG(
         CAST(strftime('%s', COALESCE(json_extract(data,'$.updated_at'),'')) AS REAL)
         - CAST(strftime('%s', COALESCE(json_extract(data,'$.run_started_at'), json_extract(data,'$.created_at'),'')) AS REAL)
       ) AS mean_duration_s,
       MAX(CASE WHEN json_extract(data,'$.conclusion') = 'failure'
                THEN COALESCE(json_extract(data,'$.updated_at'),'') ELSE NULL END) AS last_failure,
       COUNT(*) AS total_runs
FROM resources
WHERE resource_type IN ('actions','repos_actions')
  AND COALESCE(json_extract(data,'$.created_at'),'') > ?
  AND COALESCE(json_extract(data,'$.name'),'') != ''
`
			params := []any{cutoff}
			if workflow != "" {
				q += " AND COALESCE(json_extract(data,'$.name'),'') LIKE ?"
				params = append(params, "%"+workflow+"%")
			}
			if repo != "" {
				q += " AND COALESCE(json_extract(data,'$.repository.full_name'),'') = ?"
				params = append(params, repo)
			}
			q += `
GROUP BY job
ORDER BY success_rate ASC
LIMIT ?`
			params = append(params, limit)

			rows, err := db.DB().QueryContext(cmd.Context(), q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()

			out := []row{}
			for rows.Next() {
				var r row
				var meanDur sql.NullFloat64
				var lastFail sql.NullString
				if err := rows.Scan(&r.Job, &r.SuccessRate, &meanDur, &lastFail, &r.TotalRuns); err != nil {
					return apiErr(err)
				}
				if meanDur.Valid {
					r.MeanDurationS = meanDur.Float64
				}
				if lastFail.Valid {
					r.LastFailure = lastFail.String
				}
				out = append(out, r)
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}
			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&workflow, "workflow", "", "Filter by workflow/job name (substring match)")
	cmd.Flags().StringVar(&repo, "repo", "", "Filter to a specific repo (owner/name)")
	cmd.Flags().StringVar(&since, "since", "30d", "Lookback window (e.g. 7d, 30d)")
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum jobs to return")
	return cmd
}
