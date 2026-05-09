// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"encoding/json"
	"fmt"
	"regexp"
	"strings"

	"github.com/spf13/cobra"
)

// prRefRE matches three common merge styles in commit message first lines:
//   - squash-merge: "feat: do X (#1234)"
//   - explicit merge: "Merge pull request #1234 from forkname/branch"
//   - cross-repo ref: "fix #1234" / "closes #1234" — last resort, less reliable
var prRefRE = regexp.MustCompile(`\(#([0-9]+)\)|Merge pull request #([0-9]+)\b|(?i)(?:fix|fixes|close|closes|resolve|resolves)\s+#([0-9]+)\b`)

// extractPRNum returns the first PR number captured from any branch of prRefRE,
// or 0 when the message has no PR reference.
func extractPRNum(line string) int {
	m := prRefRE.FindStringSubmatch(line)
	if m == nil {
		return 0
	}
	for i := 1; i < len(m); i++ {
		if m[i] != "" {
			n := 0
			fmt.Sscanf(m[i], "%d", &n)
			return n
		}
	}
	return 0
}

// newReleaseDiffCmd compares two tags in a repo via the GitHub compare endpoint
// and enriches the result with merged PR titles parsed from commit messages.
// PR enrichment is capped at the first 30 commits to avoid rate-limit bombs.
func newReleaseDiffCmd(flags *rootFlags) *cobra.Command {
	var repo string

	cmd := &cobra.Command{
		Use:   "release-diff <tag-a> <tag-b>",
		Short: "Compare two tags in a repo: PRs, files changed, contributors",
		Example: `  github-pp-cli release-diff v1.0.0 v1.1.0 --repo acme/web
  github-pp-cli release-diff v2.3.4 v2.4.0 --repo acme/web --json`,
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 2 && !dryRunOK(flags) {
				return cmd.Help()
			}
			if dryRunOK(flags) {
				return nil
			}
			if repo == "" {
				return usageErr(fmt.Errorf("--repo is required (format owner/name)"))
			}
			parts := strings.SplitN(repo, "/", 2)
			if len(parts) != 2 {
				return usageErr(fmt.Errorf("--repo must be owner/name, got %q", repo))
			}
			tagA, tagB := args[0], args[1]

			c, err := flags.newClient()
			if err != nil {
				return err
			}

			path := fmt.Sprintf("/repos/%s/%s/compare/%s...%s", parts[0], parts[1], tagA, tagB)
			data, err := c.Get(path, nil)
			if err != nil {
				return classifyAPIError(err, flags)
			}

			var compare struct {
				Commits []struct {
					SHA    string `json:"sha"`
					Commit struct {
						Message string `json:"message"`
						Author  struct {
							Name string `json:"name"`
						} `json:"author"`
					} `json:"commit"`
					Author struct {
						Login string `json:"login"`
					} `json:"author"`
				} `json:"commits"`
				Files []json.RawMessage `json:"files"`
			}
			if err := json.Unmarshal(data, &compare); err != nil {
				return apiErr(fmt.Errorf("decode compare response: %w", err))
			}

			type pr struct {
				Number int    `json:"number"`
				Title  string `json:"title"`
				User   string `json:"user.login,omitempty"`
			}
			authorSet := map[string]struct{}{}
			prs := []pr{}
			seenPR := map[int]bool{}

			cap := len(compare.Commits)
			if cap > 30 {
				cap = 30
			}

			for i, commit := range compare.Commits {
				login := commit.Author.Login
				if login == "" {
					login = commit.Commit.Author.Name
				}
				if login != "" {
					authorSet[login] = struct{}{}
				}
				if i >= cap {
					continue
				}
				firstLine := commit.Commit.Message
				if idx := strings.IndexByte(firstLine, '\n'); idx >= 0 {
					firstLine = firstLine[:idx]
				}
				num := extractPRNum(firstLine)
				if num == 0 {
					continue
				}
				if seenPR[num] {
					continue
				}
				seenPR[num] = true
				prPath := fmt.Sprintf("/repos/%s/%s/pulls/%d", parts[0], parts[1], num)
				prData, err := c.Get(prPath, nil)
				if err != nil {
					prs = append(prs, pr{Number: num})
					continue
				}
				var prResp struct {
					Title string `json:"title"`
					User  struct {
						Login string `json:"login"`
					} `json:"user"`
				}
				_ = json.Unmarshal(prData, &prResp)
				prs = append(prs, pr{Number: num, Title: prResp.Title, User: prResp.User.Login})
			}

			authors := make([]string, 0, len(authorSet))
			for a := range authorSet {
				authors = append(authors, a)
			}

			result := struct {
				TagA          string `json:"tag_a"`
				TagB          string `json:"tag_b"`
				CommitsCount  int    `json:"commits_count"`
				FilesChanged  int    `json:"files_changed"`
				PRs           []pr   `json:"prs"`
				Authors       []string `json:"authors"`
			}{
				TagA:         tagA,
				TagB:         tagB,
				CommitsCount: len(compare.Commits),
				FilesChanged: len(compare.Files),
				PRs:          prs,
				Authors:      authors,
			}
			return printJSONFiltered(cmd.OutOrStdout(), result, flags)
		},
	}
	cmd.Flags().StringVar(&repo, "repo", "", "Repository (owner/name) — required")
	return cmd
}
