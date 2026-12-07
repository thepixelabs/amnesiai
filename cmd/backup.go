package cmd

import (
	"fmt"
	"os"
	"sort"
	"strings"

	xterm "github.com/charmbracelet/x/term"
	"github.com/spf13/cobra"

	"github.com/thepixelabs/amnesiai/internal/config"
	"github.com/thepixelabs/amnesiai/internal/core"
)

var backupCmd = &cobra.Command{
	Use:   "backup",
	Short: "Back up AI assistant configurations",
	Long: `Discovers configuration files from selected providers, scans for secrets,
archives them into a compressed tarball, optionally encrypts with age,
and saves to the configured storage backend.`,
	RunE: runBackup,
}

func init() {
	backupCmd.Flags().StringSlice("providers", nil, "providers to back up (default: all configured)")
	backupCmd.Flags().StringArray("label", nil, "labels as key=value pairs (repeatable)")
	backupCmd.Flags().String("message", "", "commit message override (default: auto-generated)")
	backupCmd.Flags().Bool("no-push", false, "skip automatic git push for git-remote mode")
	backupCmd.Flags().Bool("dry-run", false, "discover files and run secret scan without writing a backup")
	backupCmd.Flags().BoolP("details", "d", false, "show per-rule secret finding breakdown")

	rootCmd.AddCommand(backupCmd)
}

// incrementBackupCount loads config, bumps BackupCount, clears FirstRun once the
// first backup has completed, and saves.  Errors are logged but do not fail the
// backup — the data is already on disk.
func incrementBackupCount() {
	updatedCfg := cfg
	updatedCfg.BackupCount++
	if updatedCfg.FirstRun && updatedCfg.BackupCount >= 1 {
		updatedCfg.FirstRun = false
	}
	if err := config.Save(updatedCfg); err != nil {
		fmt.Fprintf(os.Stderr, "warning: could not update backup_count: %v\n", err)
	}
	cfg = updatedCfg
}

func runBackup(cmd *cobra.Command, args []string) error {
	noPush, _ := cmd.Flags().GetBool("no-push")
	dryRun, _ := cmd.Flags().GetBool("dry-run")
	showDetails, _ := cmd.Flags().GetBool("details")

	store, err := getWriteStorage(noPush)
	if err != nil {
		return err
	}

	providers, _ := cmd.Flags().GetStringSlice("providers")
	if len(providers) == 0 {
		providers = cfg.Providers
	}

	labelSlice, _ := cmd.Flags().GetStringArray("label")
	labels := make(map[string]string)
	for _, l := range labelSlice {
		parts := strings.SplitN(l, "=", 2)
		if len(parts) == 2 {
			labels[parts[0]] = parts[1]
		}
	}

	message, _ := cmd.Flags().GetString("message")
	noEncrypt := getNoEncrypt(cmd)
	forceNoEncrypt := getForceNoEncrypt(cmd)

	passphrase := ""
	if !dryRun {
		passphrase = getPassphrase(cmd)
	}

	opts := core.BackupOptions{
		Providers:      providers,
		ProjectPaths:   cfg.ProjectPaths,
		Overrides:      buildProviderOverrides(),
		Passphrase:     passphrase,
		Labels:         labels,
		Message:        message,
		NoEncrypt:      noEncrypt,
		ForceNoEncrypt: forceNoEncrypt,
		DryRun:         dryRun,
	}

	result, err := core.Backup(store, opts)
	if err != nil {
		return fmt.Errorf("backup failed: %w", err)
	}

	if dryRun {
		fmt.Fprintf(cmd.OutOrStdout(), "Dry run: would back up providers: %s\n", strings.Join(result.Providers, ", "))
		printBackupContents(cmd, result)
	} else {
		fmt.Fprintf(cmd.OutOrStdout(), "Backup complete: %s\n", result.ID)
		fmt.Fprintf(cmd.OutOrStdout(), "Providers: %s\n", strings.Join(result.Providers, ", "))
		fmt.Fprintf(cmd.OutOrStdout(), "Timestamp: %s\n", result.Timestamp.Format("2006-01-02 15:04:05 UTC"))
		printBackupContents(cmd, result)
	}

	encrypted := opts.Passphrase != ""
	isTTY := xterm.IsTerminal(os.Stdout.Fd())

	for provName, findings := range result.Findings {
		if len(findings) == 0 {
			continue
		}
		// Summary line — always printed.
		if dryRun {
			fmt.Fprintf(cmd.ErrOrStderr(),
				"WARNING: %d secret(s) detected in %s",
				len(findings), provName)
		} else if encrypted {
			fmt.Fprintf(cmd.ErrOrStderr(),
				"WARNING: %d secret(s) found in %s (encrypted in archive)",
				len(findings), provName)
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(),
				"WARNING: %d secret(s) REDACTED in %s (archive is UNENCRYPTED)",
				len(findings), provName)
		}

		// Show per-rule breakdown when -d/--details is set (or hint on TTY).
		// When piped/redirected without -d we do not emit extra detail lines.
		if showDetails {
			fmt.Fprintf(cmd.ErrOrStderr(), "\n")
			ruleCount := make(map[string]int)
			for _, f := range findings {
				ruleCount[f.Type]++
			}
			rules := make([]string, 0, len(ruleCount))
			for ruleID := range ruleCount {
				rules = append(rules, ruleID)
			}
			sort.Strings(rules)
			for _, ruleID := range rules {
				fmt.Fprintf(cmd.ErrOrStderr(), "  %dx %s\n", ruleCount[ruleID], ruleID)
			}
		} else if isTTY {
			fmt.Fprintf(cmd.ErrOrStderr(), " [pass -d for details]\n")
		} else {
			fmt.Fprintf(cmd.ErrOrStderr(), "\n")
		}
	}

	if dryRun {
		fmt.Fprintln(cmd.OutOrStdout(), "\nDry run — no backup was written.")
		return nil
	}

	incrementBackupCount()

	// Auto-prune after a successful backup, when configured. Errors are
	// downgraded to warnings inside runAutoPruneIfEnabled — the user's backup
	// already succeeded and a prune failure should not flip the exit code.
	runAutoPruneIfEnabled(cmd, cfg)

	return nil
}

// printBackupContents lists the per-provider files included in the backup and
// emits a loud warning when the archive is empty (silent-empty-backup footgun).
func printBackupContents(cmd *cobra.Command, result *core.BackupResult) {
	out := cmd.OutOrStdout()
	fmt.Fprintln(out)
	fmt.Fprintln(out, "Files backed up:")

	total := 0
	provNames := make([]string, 0, len(result.Files))
	for name := range result.Files {
		provNames = append(provNames, name)
	}
	sort.Strings(provNames)

	for _, name := range provNames {
		paths := result.Files[name]
		total += len(paths)
		fmt.Fprintf(out, "  [%s] (%d %s)\n", name, len(paths), pluralFileCLI(len(paths)))
		if !cfg.BackupShowFiles {
			continue
		}
		if len(paths) == 0 {
			fmt.Fprintln(out, "    (none)")
			continue
		}
		for _, p := range paths {
			fmt.Fprintf(out, "    %s\n", p)
		}
	}

	if total == 0 {
		fmt.Fprintln(cmd.ErrOrStderr())
		fmt.Fprintln(cmd.ErrOrStderr(), "WARNING: 0 files were backed up. Likely causes:")
		fmt.Fprintln(cmd.ErrOrStderr(), "  - Provider directories are empty or absent (~/.claude, ~/.codex, ~/.gemini, ~/.copilot, ~/.agents, ~/.config/opencode).")
		fmt.Fprintln(cmd.ErrOrStderr(), "  - The files in those directories are not in amnesiai's allowlist.")
		fmt.Fprintln(cmd.ErrOrStderr(), "    Add basenames you want backed up via [provider_overrides.<name>] extra_files in config.toml.")
		fmt.Fprintln(cmd.ErrOrStderr(), "  - No per-project paths configured. Edit ~/.amnesiai/config.toml to add them.")
	}
}

func pluralFileCLI(n int) string {
	if n == 1 {
		return "file"
	}
	return "files"
}
