// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"time"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newBottlenecksCmd surfaces stuck work across PRs and issues.
//
// Categories:
//   - pr-stale-review: open PR, no merge, last update older than --review-stale
//   - pr-red-checks: PR with a failed check_run on its head sha older than --check-stale
//   - issue-untriaged: open issue with no labels, created beyond --triage-stale
func newBottlenecksCmd(flags *rootFlags) *cobra.Command {
	var reviewStale, checkStale, triageStale string
	var org, repo string

	cmd := &cobra.Command{
		Use:   "bottlenecks",
		Short: "Stuck work: stale PR reviews, red checks, untriaged issues",
		Example: `  github-pp-cli bottlenecks
  github-pp-cli bottlenecks --review-stale 7d --triage-stale 48h --org acme`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				return nil
			}
			reviewCut, err := computeSince(reviewStale)
			if err != nil {
				return usageErr(err)
			}
			checkCut, err := computeSince(checkStale)
			if err != nil {
				return usageErr(err)
			}
			triageCut, err := computeSince(triageStale)
			if err != nil {
				return usageErr(err)
			}

			db, err := store.OpenWithContext(cmd.Context(), defaultDBPath("github-pp-cli"))
			if err != nil {
				return apiErr(err)
			}
			defer db.Close()

			type row struct {
				Kind     string  `json:"kind"`
				Repo     string  `json:"repo"`
				Number   int64   `json:"number,omitempty"`
				Reason   string  `json:"reason"`
				AgeHours float64 `json:"age_hours"`
			}

			out := []row{}
			ctx := cmd.Context()

			// pr-stale-review: open PR, not merged, updated older than reviewCut
			q1 := `
SELECT COALESCE(json_extract(data,'$.base.repo.full_name'),''),
       CAST(COALESCE(json_extract(data,'$.number'),0) AS INTEGER),
       COALESCE(json_extract(data,'$.updated_at'),'')
FROM resources
WHERE resource_type = 'pulls'
  AND json_extract(data,'$.state') = 'open'
  AND json_extract(data,'$.merged_at') IS NULL
  AND COALESCE(json_extract(data,'$.updated_at'),'') < ?
  AND COALESCE(json_extract(data,'$.updated_at'),'') != ''
`
			args1 := []any{reviewCut}
			if repo != "" {
				q1 += " AND COALESCE(json_extract(data,'$.base.repo.full_name'),'') = ?"
				args1 = append(args1, repo)
			} else if org != "" {
				q1 += " AND COALESCE(json_extract(data,'$.base.repo.full_name'),'') LIKE ?"
				args1 = append(args1, org+"/%")
			}
			rows1, err := db.DB().QueryContext(ctx, q1, args1...)
			if err == nil {
				for rows1.Next() {
					var rep, upd string
					var num int64
					if err := rows1.Scan(&rep, &num, &upd); err == nil {
						out = append(out, row{Kind: "pr-stale-review", Repo: rep, Number: num, Reason: "no review activity", AgeHours: hoursSince(upd)})
					}
				}
				rows1.Close()
			}

			// pr-red-checks: failed check_runs
			q2 := `
SELECT COALESCE(json_extract(p.data,'$.base.repo.full_name'),''),
       CAST(COALESCE(json_extract(p.data,'$.number'),0) AS INTEGER),
       COALESCE(json_extract(c.data,'$.completed_at'), json_extract(c.data,'$.started_at'),'')
FROM resources p
JOIN check_runs c
  ON json_extract(c.data,'$.head_sha') = json_extract(p.data,'$.head.sha')
WHERE p.resource_type = 'pulls'
  AND json_extract(p.data,'$.state') = 'open'
  AND json_extract(c.data,'$.conclusion') = 'failure'
  AND COALESCE(json_extract(c.data,'$.completed_at'), json_extract(c.data,'$.started_at'),'') < ?
  AND COALESCE(json_extract(c.data,'$.completed_at'), json_extract(c.data,'$.started_at'),'') != ''
`
			args2 := []any{checkCut}
			if repo != "" {
				q2 += " AND COALESCE(json_extract(p.data,'$.base.repo.full_name'),'') = ?"
				args2 = append(args2, repo)
			} else if org != "" {
				q2 += " AND COALESCE(json_extract(p.data,'$.base.repo.full_name'),'') LIKE ?"
				args2 = append(args2, org+"/%")
			}
			rows2, err := db.DB().QueryContext(ctx, q2, args2...)
			if err == nil {
				for rows2.Next() {
					var rep, upd string
					var num int64
					if err := rows2.Scan(&rep, &num, &upd); err == nil {
						out = append(out, row{Kind: "pr-red-checks", Repo: rep, Number: num, Reason: "failing checks", AgeHours: hoursSince(upd)})
					}
				}
				rows2.Close()
			}

			// issue-untriaged: open issue, no labels, created older than triageCut
			q3 := `
SELECT COALESCE(json_extract(data,'$.repository.full_name'),''),
       CAST(COALESCE(json_extract(data,'$.number'),0) AS INTEGER),
       COALESCE(json_extract(data,'$.created_at'),'')
FROM resources
WHERE resource_type = 'issues'
  AND json_extract(data,'$.state') = 'open'
  AND json_extract(data,'$.pull_request') IS NULL
  AND (json_extract(data,'$.labels') IS NULL
       OR json_array_length(json_extract(data,'$.labels')) = 0)
  AND COALESCE(json_extract(data,'$.created_at'),'') < ?
  AND COALESCE(json_extract(data,'$.created_at'),'') != ''
`
			args3 := []any{triageCut}
			if repo != "" {
				q3 += " AND COALESCE(json_extract(data,'$.repository.full_name'),'') = ?"
				args3 = append(args3, repo)
			} else if org != "" {
				q3 += " AND COALESCE(json_extract(data,'$.repository.full_name'),'') LIKE ?"
				args3 = append(args3, org+"/%")
			}
			rows3, err := db.DB().QueryContext(ctx, q3, args3...)
			if err == nil {
				for rows3.Next() {
					var rep, created string
					var num int64
					if err := rows3.Scan(&rep, &num, &created); err == nil {
						out = append(out, row{Kind: "issue-untriaged", Repo: rep, Number: num, Reason: "no labels applied", AgeHours: hoursSince(created)})
					}
				}
				rows3.Close()
			}

			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&reviewStale, "review-stale", "7d", "Threshold for stale PR review activity")
	cmd.Flags().StringVar(&checkStale, "check-stale", "24h", "Threshold for unresolved red checks")
	cmd.Flags().StringVar(&triageStale, "triage-stale", "48h", "Threshold for untriaged issues")
	cmd.Flags().StringVar(&org, "org", "", "Filter to a specific org")
	cmd.Flags().StringVar(&repo, "repo", "", "Filter to a specific repo (owner/name)")
	return cmd
}

// hoursSince parses an RFC3339 timestamp and returns hours elapsed since.
// Returns 0 on parse failure rather than failing the command.
func hoursSince(ts string) float64 {
	if ts == "" {
		return 0
	}
	t, err := time.Parse(time.RFC3339, ts)
	if err != nil {
		return 0
	}
	return time.Since(t).Hours()
}
