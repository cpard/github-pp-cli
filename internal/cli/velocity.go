// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"sort"
	"time"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newVelocityCmd computes per-repo throughput: PRs merged per day, median PR
// lifetime in hours, and counts of merged/open PRs over a window.
//
// Median is computed in Go after pulling merged PR lifetimes per-repo because
// SQLite has no MEDIAN() aggregate.
func newVelocityCmd(flags *rootFlags) *cobra.Command {
	var org, window string

	cmd := &cobra.Command{
		Use:   "velocity",
		Short: "Per-repo PR throughput: merged-per-day, median lifetime, open count",
		Example: `  github-pp-cli velocity
  github-pp-cli velocity --org acme --window 30d --json`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				return nil
			}
			cutoff, err := computeSince(window)
			if err != nil {
				return usageErr(err)
			}
			windowDays, err := parseDays(window)
			if err != nil {
				return usageErr(err)
			}
			db, err := store.OpenWithContext(cmd.Context(), defaultDBPath("github-pp-cli"))
			if err != nil {
				return apiErr(err)
			}
			defer db.Close()

			ctx := cmd.Context()

			// Collect per-repo merged PR creation/merge timestamps + open count.
			q := `
SELECT COALESCE(json_extract(data,'$.base.repo.full_name'),''),
       COALESCE(json_extract(data,'$.created_at'),''),
       COALESCE(json_extract(data,'$.merged_at'),''),
       COALESCE(json_extract(data,'$.state'),'')
FROM resources
WHERE resource_type = 'pulls'
  AND COALESCE(json_extract(data,'$.created_at'),'') > ?
`
			params := []any{cutoff}
			if org != "" {
				q += " AND COALESCE(json_extract(data,'$.base.repo.full_name'),'') LIKE ?"
				params = append(params, org+"/%")
			}
			rows, err := db.DB().QueryContext(ctx, q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()

			type bucket struct {
				lifetimes []float64 // hours
				merged    int
				open      int
			}
			byRepo := map[string]*bucket{}
			for rows.Next() {
				var rep, created, merged, state string
				if err := rows.Scan(&rep, &created, &merged, &state); err != nil {
					return apiErr(err)
				}
				b := byRepo[rep]
				if b == nil {
					b = &bucket{}
					byRepo[rep] = b
				}
				if merged != "" {
					b.merged++
					if created != "" {
						c, e1 := time.Parse(time.RFC3339, created)
						m, e2 := time.Parse(time.RFC3339, merged)
						if e1 == nil && e2 == nil {
							b.lifetimes = append(b.lifetimes, m.Sub(c).Hours())
						}
					}
				}
				if state == "open" {
					b.open++
				}
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}

			type row struct {
				ReposID         string  `json:"repos_id"`
				MergedPerDay    float64 `json:"merged_per_day"`
				MedianLifetimeH float64 `json:"median_lifetime_h"`
				TotalMerged     int     `json:"total_merged"`
				TotalOpen       int     `json:"total_open"`
			}
			out := []row{}
			for repo, b := range byRepo {
				out = append(out, row{
					ReposID:         repo,
					MergedPerDay:    float64(b.merged) / windowDays,
					MedianLifetimeH: median(b.lifetimes),
					TotalMerged:     b.merged,
					TotalOpen:       b.open,
				})
			}
			sort.Slice(out, func(i, j int) bool {
				return out[i].MergedPerDay > out[j].MergedPerDay
			})
			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&org, "org", "", "Filter to a specific org")
	cmd.Flags().StringVar(&window, "window", "30d", "Window length (e.g. 7d, 30d)")
	return cmd
}

// parseDays converts duration strings like "30d" or "24h" to days as a float.
// Used to normalize merged-per-day across user-specified windows.
func parseDays(s string) (float64, error) {
	if l := len(s); l > 1 && s[l-1] == 'd' {
		var n int
		_, err := readInt(s[:l-1], &n)
		if err != nil {
			return 0, err
		}
		return float64(n), nil
	}
	d, err := time.ParseDuration(s)
	if err != nil {
		return 0, err
	}
	return d.Hours() / 24.0, nil
}

func readInt(s string, dst *int) (int, error) {
	var n int
	for i := 0; i < len(s); i++ {
		c := s[i]
		if c < '0' || c > '9' {
			return 0, &numErr{s}
		}
		n = n*10 + int(c-'0')
	}
	*dst = n
	return len(s), nil
}

type numErr struct{ s string }

func (e *numErr) Error() string { return "invalid number: " + e.s }

// median returns the median of a copy-sorted slice of float64s, 0 when empty.
func median(xs []float64) float64 {
	n := len(xs)
	if n == 0 {
		return 0
	}
	cp := make([]float64, n)
	copy(cp, xs)
	sort.Float64s(cp)
	if n%2 == 1 {
		return cp[n/2]
	}
	return (cp[n/2-1] + cp[n/2]) / 2
}
