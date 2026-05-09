// Copyright 2026 kostas-pardalis. Licensed under Apache-2.0. See LICENSE.

package cli

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"os/exec"
	"strings"

	"github.com/cpard/github-pp-cli/internal/config"

	"github.com/spf13/cobra"
)

func newAuthCmd(flags *rootFlags) *cobra.Command {
	cmd := &cobra.Command{
		Use:   "auth",
		Short: "Manage authentication for the GitHub API",
		Long: `Manage authentication for the GitHub API.

GitHub's OpenAPI spec is silent on security schemes, so this CLI accepts a
Personal Access Token (classic or fine-grained) or an OAuth/installation token
via:

  - $GITHUB_TOKEN env var (preferred)
  - $GH_TOKEN env var (gh-cli compatibility)
  - 'github-pp-cli auth login' to persist a token in the config file
  - The currently logged-in 'gh' CLI ('github-pp-cli auth login --gh')`,
	}
	cmd.AddCommand(newAuthLoginCmd(flags))
	cmd.AddCommand(newAuthStatusCmd(flags))
	cmd.AddCommand(newAuthTokenCmd(flags))
	cmd.AddCommand(newAuthLogoutCmd(flags))
	return cmd
}

func newAuthLoginCmd(flags *rootFlags) *cobra.Command {
	var fromGH bool
	var fromStdin bool
	cmd := &cobra.Command{
		Use:   "login",
		Short: "Persist a GitHub token to the local config",
		Example: strings.Trim(`
  # Reuse a logged-in gh CLI session
  github-pp-cli auth login --gh

  # Read a token from stdin
  echo $TOKEN | github-pp-cli auth login --stdin

  # Read a token interactively (when on a TTY)
  github-pp-cli auth login
`, "\n"),
		Annotations: map[string]string{"mcp:hidden": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				fmt.Fprintln(cmd.OutOrStdout(), "would persist a GitHub token to the config file")
				return nil
			}
			var token string
			switch {
			case fromGH:
				out, err := exec.CommandContext(cmd.Context(), "gh", "auth", "token").Output()
				if err != nil {
					return fmt.Errorf("gh auth token failed: %w (run 'gh auth login' first)", err)
				}
				token = strings.TrimSpace(string(out))
			case fromStdin:
				r := bufio.NewReader(os.Stdin)
				line, err := r.ReadString('\n')
				if err != nil && line == "" {
					return fmt.Errorf("reading token from stdin: %w", err)
				}
				token = strings.TrimSpace(line)
			default:
				if !isTerminal(cmd.OutOrStdout()) {
					return fmt.Errorf("auth login: pass --gh, --stdin, or run on a TTY")
				}
				fmt.Fprint(cmd.ErrOrStderr(), "Paste a GitHub Personal Access Token: ")
				r := bufio.NewReader(os.Stdin)
				line, err := r.ReadString('\n')
				if err != nil && line == "" {
					return fmt.Errorf("reading token: %w", err)
				}
				token = strings.TrimSpace(line)
			}
			if token == "" {
				return fmt.Errorf("auth login: empty token")
			}
			cfg, err := config.Load(flags.configPath)
			if err != nil {
				return err
			}
			cfg.AuthHeaderVal = "Bearer " + token
			cfg.AuthSource = "config"
			if err := cfg.Save(); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}
			out := map[string]any{
				"saved":      true,
				"path":       cfg.Path,
				"masked":     maskToken(token),
				"auth_source": cfg.AuthSource,
			}
			if flags.asJSON || !isTerminal(cmd.OutOrStdout()) {
				return printJSONFiltered(cmd.OutOrStdout(), out, flags)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Token saved to %s (token: %s)\n", cfg.Path, maskToken(token))
			return nil
		},
	}
	cmd.Flags().BoolVar(&fromGH, "gh", false, "Read the token from 'gh auth token'")
	cmd.Flags().BoolVar(&fromStdin, "stdin", false, "Read the token from stdin")
	return cmd
}

func newAuthStatusCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:         "status",
		Short:       "Show auth status (source, mask, validation)",
		Example:     "  github-pp-cli auth status\n  github-pp-cli auth status --json",
		Annotations: map[string]string{"mcp:read-only": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(flags.configPath)
			if err != nil {
				return err
			}
			tok := strings.TrimPrefix(cfg.AuthHeaderVal, "Bearer ")
			report := map[string]any{
				"configured":  tok != "",
				"auth_source": cfg.AuthSource,
				"base_url":    cfg.BaseURL,
				"config_path": cfg.Path,
			}
			if tok != "" {
				report["token_mask"] = maskToken(tok)
				if !dryRunOK(flags) {
					login, scopes, err := probeUser(cmd.Context(), cfg.BaseURL, "Bearer "+tok)
					if err == nil {
						report["login"] = login
						report["scopes"] = scopes
						report["valid"] = true
					} else {
						report["valid"] = false
						report["error"] = err.Error()
					}
				}
			}
			if flags.asJSON || !isTerminal(cmd.OutOrStdout()) {
				return printJSONFiltered(cmd.OutOrStdout(), report, flags)
			}
			if tok == "" {
				fmt.Fprintln(cmd.OutOrStdout(), "Not logged in. Set $GITHUB_TOKEN or run 'github-pp-cli auth login --gh'.")
				return nil
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Logged in (%s) with token %s\n", cfg.AuthSource, maskToken(tok))
			if v, ok := report["login"]; ok {
				fmt.Fprintf(cmd.OutOrStdout(), "  user:   %s\n", v)
			}
			if v, ok := report["scopes"]; ok {
				if scopes, ok := v.([]string); ok {
					fmt.Fprintf(cmd.OutOrStdout(), "  scopes: %s\n", strings.Join(scopes, ", "))
				}
			}
			return nil
		},
	}
}

func newAuthTokenCmd(flags *rootFlags) *cobra.Command {
	var plain bool
	cmd := &cobra.Command{
		Use:         "token",
		Short:       "Print the configured token (masked by default)",
		Annotations: map[string]string{"mcp:hidden": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			cfg, err := config.Load(flags.configPath)
			if err != nil {
				return err
			}
			tok := strings.TrimPrefix(cfg.AuthHeaderVal, "Bearer ")
			if tok == "" {
				return fmt.Errorf("no token configured")
			}
			if plain {
				fmt.Fprintln(cmd.OutOrStdout(), tok)
			} else {
				fmt.Fprintln(cmd.OutOrStdout(), maskToken(tok))
			}
			return nil
		},
	}
	cmd.Flags().BoolVar(&plain, "plain", false, "Print the bare token (UNMASKED — for piping)")
	return cmd
}

func newAuthLogoutCmd(flags *rootFlags) *cobra.Command {
	return &cobra.Command{
		Use:         "logout",
		Short:       "Remove the persisted token from the config file",
		Annotations: map[string]string{"mcp:hidden": "true"},
		RunE: func(cmd *cobra.Command, args []string) error {
			if dryRunOK(flags) {
				fmt.Fprintln(cmd.OutOrStdout(), "would clear the persisted token")
				return nil
			}
			cfg, err := config.Load(flags.configPath)
			if err != nil {
				return err
			}
			cfg.AuthHeaderVal = ""
			cfg.AuthSource = ""
			if err := cfg.Save(); err != nil {
				return fmt.Errorf("saving config: %w", err)
			}
			fmt.Fprintf(cmd.OutOrStdout(), "Cleared token from %s\n", cfg.Path)
			return nil
		},
	}
}

// maskToken returns a redacted form preserving only the last 4 characters.
func maskToken(tok string) string {
	if len(tok) <= 4 {
		return "***"
	}
	return "***" + tok[len(tok)-4:]
}

// probeUser hits GET /user with the supplied auth header and reports the login
// and X-OAuth-Scopes header. Used by auth status to verify the token is live.
func probeUser(ctx context.Context, baseURL, authHeader string) (login string, scopes []string, err error) {
	req, err := http.NewRequestWithContext(ctx, "GET", strings.TrimRight(baseURL, "/")+"/user", nil)
	if err != nil {
		return "", nil, err
	}
	req.Header.Set("Authorization", authHeader)
	req.Header.Set("Accept", "application/vnd.github+json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return "", nil, err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return "", nil, fmt.Errorf("GET /user returned %d", resp.StatusCode)
	}
	var body struct {
		Login string `json:"login"`
	}
	_ = json.NewDecoder(resp.Body).Decode(&body)
	if h := resp.Header.Get("X-OAuth-Scopes"); h != "" {
		for _, s := range strings.Split(h, ",") {
			s = strings.TrimSpace(s)
			if s != "" {
				scopes = append(scopes, s)
			}
		}
	}
	return body.Login, scopes, nil
}
