// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/spf13/cobra"
)

// newPRShipCheckCmd computes a one-shot rollup of merge readiness for a PR.
// Typed exit codes:
//
//	0 = mergeable (mergeable_state == "clean")
//	2 = blocked on reviews or required checks
//	3 = conflicted with base (merge conflicts)
func newPRShipCheckCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "ship-check <repo>#<pr>",
		Short: "Required reviewers, branch protection, checks, and conflicts for a PR (typed exit)",
		Example: `  github-pp-cli ship-check acme/web#1234
  github-pp-cli ship-check acme/web#1234 --json`,
		Annotations: map[string]string{
			"pp:typed-exit-codes": "0,2,3",
			"mcp:read-only":       "true",
		},
		RunE: func(cmd *cobra.Command, args []string) error {
			if len(args) < 1 && !dryRunOK(flags) {
				return cmd.Help()
			}
			if dryRunOK(flags) {
				return nil
			}
			owner, name, prNum, err := parseRepoPR(args[0])
			if err != nil {
				return usageErr(err)
			}

			c, err := flags.newClient()
			if err != nil {
				return err
			}

			prPath := fmt.Sprintf("/repos/%s/%s/pulls/%d", owner, name, prNum)
			prRaw, err := c.Get(prPath, nil)
			if err != nil {
				return classifyAPIError(err, flags)
			}
			var pr struct {
				Mergeable          *bool  `json:"mergeable"`
				MergeableState     string `json:"mergeable_state"`
				RequestedReviewers []struct {
					Login string `json:"login"`
				} `json:"requested_reviewers"`
				Head struct {
					SHA string `json:"sha"`
				} `json:"head"`
				Base struct {
					Ref string `json:"ref"`
				} `json:"base"`
			}
			if err := json.Unmarshal(prRaw, &pr); err != nil {
				return apiErr(fmt.Errorf("decode PR: %w", err))
			}

			type checkRow struct {
				Name       string `json:"name"`
				Conclusion string `json:"conclusion,omitempty"`
			}
			var checks []checkRow
			if pr.Head.SHA != "" {
				checkPath := fmt.Sprintf("/repos/%s/%s/commits/%s/check-runs", owner, name, pr.Head.SHA)
				checkRaw, err := c.Get(checkPath, nil)
				if err == nil {
					var resp struct {
						CheckRuns []struct {
							Name       string `json:"name"`
							Conclusion string `json:"conclusion"`
						} `json:"check_runs"`
					}
					_ = json.Unmarshal(checkRaw, &resp)
					for _, cr := range resp.CheckRuns {
						checks = append(checks, checkRow{Name: cr.Name, Conclusion: cr.Conclusion})
					}
				}
			}

			// Branch protection (404 = no protection)
			var requiredReviewers int
			var requiredContexts []string
			if pr.Base.Ref != "" {
				protPath := fmt.Sprintf("/repos/%s/%s/branches/%s/protection", owner, name, pr.Base.Ref)
				protRaw, err := c.Get(protPath, nil)
				if err == nil {
					var prot struct {
						RequiredPullRequestReviews struct {
							RequiredApprovingReviewCount int `json:"required_approving_review_count"`
						} `json:"required_pull_request_reviews"`
						RequiredStatusChecks struct {
							Contexts []string `json:"contexts"`
						} `json:"required_status_checks"`
					}
					if json.Unmarshal(protRaw, &prot) == nil {
						requiredReviewers = prot.RequiredPullRequestReviews.RequiredApprovingReviewCount
						requiredContexts = prot.RequiredStatusChecks.Contexts
					}
				}
			}

			// Identify missing required check contexts.
			ranNames := map[string]string{}
			for _, c := range checks {
				ranNames[c.Name] = c.Conclusion
			}
			missingChecks := []string{}
			for _, ctx := range requiredContexts {
				if conc, ok := ranNames[ctx]; !ok || conc != "success" {
					missingChecks = append(missingChecks, ctx)
				}
			}

			// Reviewers still requested == "missing" approvals proxy.
			var requestedLogins []string
			for _, r := range pr.RequestedReviewers {
				requestedLogins = append(requestedLogins, r.Login)
			}

			type blocker struct {
				Kind   string `json:"kind"`
				Detail string `json:"detail"`
			}
			blockers := []blocker{}
			for _, ctx := range missingChecks {
				blockers = append(blockers, blocker{Kind: "required-check", Detail: ctx})
			}
			if len(requestedLogins) > 0 {
				blockers = append(blockers, blocker{Kind: "pending-reviewer", Detail: strings.Join(requestedLogins, ",")})
			}
			if requiredReviewers > 0 && len(requestedLogins) > 0 {
				blockers = append(blockers, blocker{Kind: "required-approvals", Detail: fmt.Sprintf("%d required", requiredReviewers)})
			}

			// Decide exit code from mergeable_state.
			exitCode := 0
			switch pr.MergeableState {
			case "clean":
				exitCode = 0
			case "dirty":
				exitCode = 3
			case "behind":
				if pr.Mergeable != nil && !*pr.Mergeable {
					exitCode = 3
				} else {
					exitCode = 2
				}
			default:
				if len(blockers) > 0 {
					exitCode = 2
				} else if pr.MergeableState == "" {
					exitCode = 0
				} else {
					exitCode = 2
				}
			}

			result := map[string]any{
				"mergeable":           pr.Mergeable,
				"mergeable_state":     pr.MergeableState,
				"blockers":            blockers,
				"required_reviewers":  requiredReviewers,
				"missing_reviewers":   requestedLogins,
				"required_checks":     requiredContexts,
				"missing_checks":      missingChecks,
				"checks":              checks,
			}

			if err := printJSONFiltered(cmd.OutOrStdout(), result, flags); err != nil {
				return err
			}
			if exitCode == 0 {
				return nil
			}
			return &cliError{code: exitCode, err: fmt.Errorf("ship-check: mergeable_state=%q exit=%d", pr.MergeableState, exitCode)}
		},
	}
	return cmd
}

// parseRepoPR splits "owner/name#1234" into its components.
func parseRepoPR(s string) (string, string, int, error) {
	hash := strings.Index(s, "#")
	if hash <= 0 || hash == len(s)-1 {
		return "", "", 0, fmt.Errorf("expected <owner>/<repo>#<pr>, got %q", s)
	}
	repo := s[:hash]
	prStr := s[hash+1:]
	parts := strings.SplitN(repo, "/", 2)
	if len(parts) != 2 || parts[0] == "" || parts[1] == "" {
		return "", "", 0, fmt.Errorf("repo must be owner/name in %q", s)
	}
	var num int
	if _, err := fmt.Sscanf(prStr, "%d", &num); err != nil || num <= 0 {
		return "", "", 0, fmt.Errorf("invalid PR number in %q", s)
	}
	return parts[0], parts[1], num, nil
}
