// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"context"
	"database/sql"
	"sort"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newRequiredChecksAuditCmd compares branch-protection required check contexts
// against the actual workflow run names that landed on main/master in the
// recent past. Surfaces drift between what's enforced and what runs.
func newRequiredChecksAuditCmd(flags *rootFlags) *cobra.Command {
	var org, repo string
	var limit int

	cmd := &cobra.Command{
		Use:   "required-checks-audit",
		Short: "Drift between required-status-check contexts and what actually ran",
		Example: `  github-pp-cli required-checks-audit --org acme
  github-pp-cli required-checks-audit --repo acme/web --json`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				return nil
			}
			if org == "" && repo == "" {
				return usageErr(errMsg("--org or --repo is required"))
			}
			db, err := store.OpenWithContext(cmd.Context(), defaultDBPath("github-pp-cli"))
			if err != nil {
				return apiErr(err)
			}
			defer db.Close()

			ctx := cmd.Context()

			// Fetch protected main/master branches in scope.
			q := `
SELECT '' AS repo,
       COALESCE(json_extract(data,'$.name'),'') AS branch_name,
       COALESCE(json_extract(data,'$.protection.required_status_checks.contexts'),'[]') AS contexts
FROM resources
WHERE resource_type = 'branches'
  AND json_extract(data,'$.name') IN ('main','master')
`
			params := []any{}
			if repo != "" {
				// branches resources don't carry parent repo full_name reliably;
				// match on the self-link URL path which contains owner/repo.
				q += " AND COALESCE(json_extract(data,'$._links.self'),'') LIKE ?"
				params = append(params, "%/repos/"+repo+"/%")
			} else if org != "" {
				q += " AND COALESCE(json_extract(data,'$._links.self'),'') LIKE ?"
				params = append(params, "%/repos/"+org+"/%")
			}
			q += " LIMIT ?"
			params = append(params, limit)

			rows, err := db.DB().QueryContext(ctx, q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()

			type out struct {
				Repo             string   `json:"repo"`
				Required         []string `json:"required"`
				ActualUnique     []string `json:"actual_unique"`
				DriftOnlyRequired []string `json:"drift_only_required"`
				DriftOnlyActual   []string `json:"drift_only_actual"`
			}

			results := []out{}
			for rows.Next() {
				var rep, branch, contextsJSON string
				if err := rows.Scan(&rep, &branch, &contextsJSON); err != nil {
					return apiErr(err)
				}
				required := decodeStringArray(contextsJSON)
				actual := fetchActualMainCheckNames(ctx, db.DB(), rep)

				reqSet := toSet(required)
				actSet := toSet(actual)
				onlyReq := []string{}
				for _, r := range required {
					if !actSet[r] {
						onlyReq = append(onlyReq, r)
					}
				}
				onlyAct := []string{}
				for _, a := range actual {
					if !reqSet[a] {
						onlyAct = append(onlyAct, a)
					}
				}
				sort.Strings(required)
				sort.Strings(actual)
				sort.Strings(onlyReq)
				sort.Strings(onlyAct)
				results = append(results, out{
					Repo:              rep,
					Required:          required,
					ActualUnique:      actual,
					DriftOnlyRequired: onlyReq,
					DriftOnlyActual:   onlyAct,
				})
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}
			return printJSONFiltered(cmd.OutOrStdout(), results, flags)
		},
	}
	cmd.Flags().StringVar(&org, "org", "", "Filter to a specific org")
	cmd.Flags().StringVar(&repo, "repo", "", "Filter to a specific repo (owner/name)")
	cmd.Flags().IntVar(&limit, "limit", 10, "Maximum repos to return")
	return cmd
}

// fetchActualMainCheckNames returns distinct workflow-run names observed on
// main for the most recent runs of a single repo.
func fetchActualMainCheckNames(ctx context.Context, db *sql.DB, repo string) []string {
	q := `
SELECT DISTINCT COALESCE(json_extract(data,'$.name'),'') AS name
FROM resources
WHERE resource_type IN ('actions','repos_actions')
  AND COALESCE(json_extract(data,'$.repository.full_name'),'') = ?
  AND json_extract(data,'$.head_branch') = 'main'
  AND COALESCE(json_extract(data,'$.name'),'') != ''
ORDER BY COALESCE(json_extract(data,'$.created_at'),'') DESC
LIMIT 30`
	rows, err := db.QueryContext(ctx, q, repo)
	if err != nil {
		return nil
	}
	defer rows.Close()
	out := []string{}
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err == nil {
			out = append(out, n)
		}
	}
	return out
}

func decodeStringArray(s string) []string {
	out := []string{}
	if s == "" || s == "[]" {
		return out
	}
	// Hand-roll a cheap JSON string-array parser (avoids importing encoding/json
	// solely for this).
	inStr := false
	var cur []byte
	for i := 0; i < len(s); i++ {
		ch := s[i]
		if !inStr {
			if ch == '"' {
				inStr = true
				cur = cur[:0]
			}
			continue
		}
		if ch == '\\' && i+1 < len(s) {
			cur = append(cur, s[i+1])
			i++
			continue
		}
		if ch == '"' {
			out = append(out, string(cur))
			inStr = false
			continue
		}
		cur = append(cur, ch)
	}
	return out
}

func toSet(xs []string) map[string]bool {
	m := map[string]bool{}
	for _, x := range xs {
		m[x] = true
	}
	return m
}

type errStr string

func (e errStr) Error() string { return string(e) }

func errMsg(s string) error { return errStr(s) }
