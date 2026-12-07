package core

import (
	"fmt"
	"strings"

	"github.com/thepixelabs/amnesiai/internal/provider"
	"github.com/thepixelabs/amnesiai/internal/storage"
)

// DiffEntry is re-exported from provider for convenience.
type DiffEntry = provider.DiffEntry

// DiffOptions controls the diff operation.
type DiffOptions struct {
	BackupID     string                               // compare against this backup (empty = latest)
	Providers    []string                             // subset of providers to diff
	ProjectPaths []string                             // per-project directories forwarded to provider constructors
	Overrides    map[string]provider.ProviderOverride // per-provider allowlist tweaks
	Passphrase   string                               // decryption passphrase for the backup
}

// DiffResult holds the diff output for all requested providers.
type DiffResult struct {
	BackupID string
	Entries  map[string][]provider.DiffEntry // keyed by provider name
}

// Diff compares the current on-disk state against a stored backup snapshot.
func Diff(store storage.Storage, opts DiffOptions) (*DiffResult, error) {
	loaded, err := LoadBackup(store, opts.BackupID, opts.Passphrase)
	if err != nil {
		return nil, err
	}

	// Build per-provider snapshots.
	providerSnapshots := make(map[string]map[string][]byte)
	for _, entry := range loaded.Manifest {
		if len(opts.Providers) > 0 && !containsString(opts.Providers, entry.Provider) {
			continue
		}
		data, ok := loaded.ArchiveFiles[entry.ArchPath]
		if !ok {
			continue
		}
		if _, ok := providerSnapshots[entry.Provider]; !ok {
			providerSnapshots[entry.Provider] = make(map[string][]byte)
		}
		providerSnapshots[entry.Provider][entry.OrigPath] = data
	}

	// Diff each provider.
	result := &DiffResult{
		BackupID: loaded.BackupID,
		Entries:  make(map[string][]provider.DiffEntry),
	}

	providerNames := opts.Providers
	if len(providerNames) == 0 {
		for name := range providerSnapshots {
			providerNames = append(providerNames, name)
		}
	}

	for _, name := range providerNames {
		p, err := provider.Get(name, provider.ProviderOpts{
			ProjectPaths: opts.ProjectPaths,
			Overrides:    opts.Overrides,
		})
		if err != nil {
			return nil, fmt.Errorf("get provider %s: %w", name, err)
		}

		snapshot := providerSnapshots[name]
		if snapshot == nil {
			snapshot = make(map[string][]byte)
		}

		diffs, err := p.Diff(snapshot)
		if err != nil {
			return nil, fmt.Errorf("diff provider %s: %w", name, err)
		}
		result.Entries[name] = diffs
	}

	return result, nil
}

// FormatLineDiff produces a compact unified-style line diff between before and
// after byte slices. It caps output at maxLines (0 = unlimited) so large files
// stay readable in terminal prompts.
func FormatLineDiff(before, after []byte, maxLines int) string {
	aLines := splitLines(before)
	bLines := splitLines(after)

	// Simple LCS table for clean line-level diffs; guard memory for huge files.
	const maxCells = 2000 * 2000
	if len(aLines)*len(bLines) > maxCells {
		return fmt.Sprintf("  (file too large for inline diff: %d -> %d lines)\n", len(aLines), len(bLines))
	}

	n, m := len(aLines), len(bLines)
	dp := make([][]int, n+1)
	for i := range dp {
		dp[i] = make([]int, m+1)
	}
	for i := n - 1; i >= 0; i-- {
		for j := m - 1; j >= 0; j-- {
			if aLines[i] == bLines[j] {
				dp[i][j] = dp[i+1][j+1] + 1
			} else if dp[i+1][j] >= dp[i][j+1] {
				dp[i][j] = dp[i+1][j]
			} else {
				dp[i][j] = dp[i][j+1]
			}
		}
	}

	type diffOp struct {
		kind byte // ' ', '-', '+'
		line string
	}
	var ops []diffOp
	i, j := 0, 0
	for i < n && j < m {
		switch {
		case aLines[i] == bLines[j]:
			ops = append(ops, diffOp{' ', aLines[i]})
			i++
			j++
		case dp[i+1][j] >= dp[i][j+1]:
			ops = append(ops, diffOp{'-', aLines[i]})
			i++
		default:
			ops = append(ops, diffOp{'+', bLines[j]})
			j++
		}
	}
	for ; i < n; i++ {
		ops = append(ops, diffOp{'-', aLines[i]})
	}
	for ; j < m; j++ {
		ops = append(ops, diffOp{'+', bLines[j]})
	}

	// Emit changed lines with 2 lines of surrounding context.
	const ctx = 2
	include := make([]bool, len(ops))
	for idx, op := range ops {
		if op.kind == ' ' {
			continue
		}
		lo := idx - ctx
		if lo < 0 {
			lo = 0
		}
		hi := idx + ctx
		if hi >= len(ops) {
			hi = len(ops) - 1
		}
		for k := lo; k <= hi; k++ {
			include[k] = true
		}
	}

	var sb strings.Builder
	emitted := 0
	inGap := false
	for idx, op := range ops {
		if !include[idx] {
			if emitted > 0 {
				inGap = true
			}
			continue
		}
		if inGap {
			sb.WriteString("  ...\n")
			inGap = false
		}
		if maxLines > 0 && emitted >= maxLines {
			sb.WriteString("  ... (diff truncated)\n")
			break
		}
		fmt.Fprintf(&sb, "  %c %s\n", op.kind, op.line)
		emitted++
	}
	return sb.String()
}

func splitLines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := strings.TrimSuffix(string(data), "\n")
	return strings.Split(s, "\n")
}
