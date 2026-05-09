// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"database/sql"
	"strings"
	"time"

	"github.com/cpard/github-pp-cli/internal/store"
	"github.com/spf13/cobra"
)

// newWhoBrokeMainCmd identifies the offending commit/author for each red
// main-branch workflow run since a watermark. Joins repos_actions to
// repos_commits on head_sha.
func newWhoBrokeMainCmd(flags *rootFlags) *cobra.Command {
	var since string
	var limit int

	cmd := &cobra.Command{
		Use:   "who-broke-main [repo]",
		Short: "Identify offending commit for each red main-branch run",
		Example: `  github-pp-cli who-broke-main
  github-pp-cli who-broke-main acme/web --since 7d --json`,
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

			repo := ""
			if len(args) > 0 {
				repo = args[0]
			}

			q := `
SELECT CAST(COALESCE(json_extract(a.data,'$.id'),0) AS INTEGER) AS run_id,
       COALESCE(json_extract(a.data,'$.repository.full_name'),'') AS repo,
       COALESCE(json_extract(a.data,'$.head_sha'),'') AS sha,
       COALESCE(json_extract(a.data,'$.run_started_at'), json_extract(a.data,'$.created_at'),'') AS started_at,
       COALESCE(json_extract(a.data,'$.updated_at'),'') AS ended_at,
       COALESCE(json_extract(c.data,'$.author.login'),'') AS author,
       COALESCE(json_extract(c.data,'$.commit.message'),'') AS message
FROM resources a
LEFT JOIN resources c
  ON c.resource_type IN ('commits','repos_commits')
  AND json_extract(c.data,'$.sha') = json_extract(a.data,'$.head_sha')
WHERE a.resource_type IN ('actions','repos_actions')
  AND json_extract(a.data,'$.head_branch') = 'main'
  AND json_extract(a.data,'$.conclusion') = 'failure'
  AND COALESCE(json_extract(a.data,'$.created_at'),'') > ?
`
			params := []any{cutoff}
			if repo != "" {
				q += " AND COALESCE(json_extract(a.data,'$.repository.full_name'),'') = ?"
				params = append(params, repo)
			}
			q += " ORDER BY started_at DESC LIMIT ?"
			params = append(params, limit)

			rows, err := db.DB().QueryContext(cmd.Context(), q, params...)
			if err != nil {
				return apiErr(err)
			}
			defer rows.Close()

			type row struct {
				RunID            int64   `json:"run_id"`
				Repo             string  `json:"repo"`
				SHA              string  `json:"sha"`
				StartedAt        string  `json:"started_at"`
				EndedAt          string  `json:"ended_at"`
				RedDurationS     float64 `json:"red_duration_s"`
				Author           string  `json:"author,omitempty"`
				MessageFirstLine string  `json:"message_first_line,omitempty"`
			}
			out := []row{}
			for rows.Next() {
				var r row
				var author, message sql.NullString
				if err := rows.Scan(&r.RunID, &r.Repo, &r.SHA, &r.StartedAt, &r.EndedAt, &author, &message); err != nil {
					return apiErr(err)
				}
				if author.Valid {
					r.Author = author.String
				}
				if message.Valid {
					line := message.String
					if i := strings.IndexByte(line, '\n'); i >= 0 {
						line = line[:i]
					}
					r.MessageFirstLine = line
				}
				if r.StartedAt != "" && r.EndedAt != "" {
					s, e1 := time.Parse(time.RFC3339, r.StartedAt)
					e, e2 := time.Parse(time.RFC3339, r.EndedAt)
					if e1 == nil && e2 == nil {
						r.RedDurationS = e.Sub(s).Seconds()
					}
				}
				out = append(out, r)
			}
			if err := rows.Err(); err != nil {
				return apiErr(err)
			}
			return printJSONFiltered(cmd.OutOrStdout(), out, flags)
		},
	}
	cmd.Flags().StringVar(&since, "since", "7d", "Lookback window (e.g. 24h, 7d)")
	cmd.Flags().IntVar(&limit, "limit", 20, "Maximum runs to return")
	return cmd
}
