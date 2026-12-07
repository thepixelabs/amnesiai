// Package scan provides secret detection using gitleaks, producing redacted
// copies of data with findings describing what was detected.
package scan

import (
	"bytes"
	"fmt"
	"sort"
	"sync"

	"github.com/rs/zerolog"
	"github.com/zricethezav/gitleaks/v8/detect"
)

var (
	configureLoggingOnce sync.Once
	detectorOnce         sync.Once
	cachedDetector       *detect.Detector
	detectorInitErr      error
	detectorMu           sync.Mutex
)

// Finding describes a single secret detected in a byte slice.
type Finding struct {
	Type      string // rule description (e.g. "AWS Access Key")
	StartByte int    // start offset in the original data
	EndByte   int    // end offset (exclusive) in the original data
}

func getDetector() (*detect.Detector, error) {
	detectorOnce.Do(func() {
		cachedDetector, detectorInitErr = detect.NewDetectorDefaultConfig()
	})
	if detectorInitErr != nil {
		return nil, fmt.Errorf("gitleaks config: %w", detectorInitErr)
	}
	return cachedDetector, nil
}

// detectFindings runs gitleaks on data and returns the raw findings without
// modifying data. It is the shared core used by Scan and ScanReport.
func detectFindings(path string, data []byte) ([]Finding, error) {
	detector, err := getDetector()
	if err != nil {
		return nil, err
	}

	//nolint:staticcheck // gitleaks v8 Detect() requires detect.Fragment until v9
	fragment := detect.Fragment{
		Raw:      string(data),
		FilePath: path,
	}

	detectorMu.Lock()
	gitleaksFindings := detector.Detect(fragment)
	detectorMu.Unlock()

	if len(gitleaksFindings) == 0 {
		return nil, nil
	}

	// Track per-secret search cursors so duplicate occurrences of the same
	// secret value resolve to distinct byte offsets instead of all pointing at
	// the first match.
	searchCursor := make(map[string]int)
	seenSpans := make(map[[2]int]bool)

	var findings []Finding
	for _, f := range gitleaksFindings {
		if f.Secret == "" {
			continue
		}
		needle := []byte(f.Secret)
		from := searchCursor[f.Secret]
		idx := -1
		if from <= len(data) {
			if rel := bytes.Index(data[from:], needle); rel >= 0 {
				idx = from + rel
			}
		}
		if idx < 0 {
			// Two distinct rules matched the same occurrence of the secret;
			// fall back to searching from 0.
			idx = bytes.Index(data, needle)
		}
		if idx < 0 {
			continue
		}

		startIdx := idx
		endIdx := idx + len(needle)
		if endIdx > searchCursor[f.Secret] {
			searchCursor[f.Secret] = endIdx
		}

		span := [2]int{startIdx, endIdx}
		if seenSpans[span] {
			continue
		}
		seenSpans[span] = true

		findings = append(findings, Finding{
			Type:      f.RuleID,
			StartByte: startIdx,
			EndByte:   endIdx,
		})
	}

	// Return sorted ascending by start byte (longest match first on ties).
	sort.Slice(findings, func(i, j int) bool {
		if findings[i].StartByte != findings[j].StartByte {
			return findings[i].StartByte < findings[j].StartByte
		}
		return findings[i].EndByte > findings[j].EndByte
	})

	return findings, nil
}

// mergeOverlapping collapses overlapping findings into non-overlapping spans
// sorted ascending by StartByte, preventing slice-bounds corruption during
// in-place redaction when multiple rules match overlapping byte ranges.
func mergeOverlapping(sorted []Finding) []Finding {
	if len(sorted) <= 1 {
		return sorted
	}
	merged := make([]Finding, 0, len(sorted))
	cur := sorted[0]
	for _, next := range sorted[1:] {
		if next.StartByte < cur.EndByte {
			if next.EndByte > cur.EndByte {
				cur.EndByte = next.EndByte
			}
			continue
		}
		merged = append(merged, cur)
		cur = next
	}
	merged = append(merged, cur)
	return merged
}

// Scan runs the gitleaks detector on the given data (associated with path for
// context) and returns a redacted copy of the data plus all findings.
// If no secrets are found, redacted is identical to data and findings is nil.
func Scan(path string, data []byte) (redacted []byte, findings []Finding, err error) {
	configureLoggingOnce.Do(func() {
		zerolog.SetGlobalLevel(zerolog.ErrorLevel)
	})

	findings, err = detectFindings(path, data)
	if err != nil {
		return nil, nil, err
	}
	if len(findings) == 0 {
		return data, nil, nil
	}

	// Collapse overlapping spans, then apply replacements from end to start so
	// earlier byte offsets remain valid.
	spans := mergeOverlapping(findings)
	redacted = make([]byte, len(data))
	copy(redacted, data)
	for i := len(spans) - 1; i >= 0; i-- {
		f := spans[i]
		replacement := []byte(fmt.Sprintf("<REDACTED:%s>", f.Type))
		tail := append([]byte(nil), redacted[f.EndByte:]...)
		redacted = append(redacted[:f.StartByte], replacement...)
		redacted = append(redacted, tail...)
	}

	return redacted, findings, nil
}

// ScanReport runs the gitleaks detector on data without modifying it.
// It returns findings describing detected secrets but leaves data untouched.
// This is the correct function to use when the caller will encrypt the archive,
// making in-place redaction unnecessary and lossy.
//
// Callers MUST treat a non-nil error as a hard failure: if the scanner cannot
// initialise, the backup must not proceed (fail-closed security posture).
func ScanReport(path string, data []byte) ([]Finding, error) {
	configureLoggingOnce.Do(func() {
		zerolog.SetGlobalLevel(zerolog.ErrorLevel)
	})
	return detectFindings(path, data)
}
