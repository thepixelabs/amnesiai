package scan_test

import (
	"bytes"
	"strings"
	"testing"

	"github.com/thepixelabs/amnesiai/internal/scan"
)

// TestScan_RedactsAWSAccessToken verifies that a string containing an AWS
// access key pattern is redacted and the finding is reported.
func TestScan_RedactsAWSAccessToken(t *testing.T) {
	// AKIA234567ABCDEF2345 matches the aws-access-token gitleaks rule.
	// It is not in gitleaks' allowlist (only "EXAMPLE" variants are).
	input := []byte("ACCESS_KEY_ID=AKIA234567ABCDEF2345")

	redacted, findings, err := scan.Scan("settings.json", input)
	if err != nil {
		t.Fatalf("Scan: unexpected error: %v", err)
	}

	if len(findings) == 0 {
		t.Fatal("expected at least one finding for AWS access key, got none")
	}

	// Confirm the finding carries the correct rule ID.
	found := false
	for _, f := range findings {
		if f.Type == "aws-access-token" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected finding with Type %q; got findings: %+v", "aws-access-token", findings)
	}

	// Confirm the raw key is gone from the redacted output.
	if bytes.Contains(redacted, []byte("AKIA234567ABCDEF2345")) {
		t.Errorf("redacted output still contains the raw secret: %q", redacted)
	}

	// Confirm the redaction placeholder is present.
	want := "<REDACTED:aws-access-token>"
	if !strings.Contains(string(redacted), want) {
		t.Errorf("redacted output does not contain %q; got: %q", want, redacted)
	}
}

// TestScan_CleanContentPassesThroughUnchanged verifies that content with no
// secrets is returned byte-for-byte identical with zero findings.
func TestScan_CleanContentPassesThroughUnchanged(t *testing.T) {
	input := []byte(`{"theme": "dark", "fontSize": 14, "autoSave": true}`)

	redacted, findings, err := scan.Scan("settings.json", input)
	if err != nil {
		t.Fatalf("Scan: unexpected error: %v", err)
	}

	if len(findings) != 0 {
		t.Errorf("expected no findings for clean content, got: %+v", findings)
	}

	if !bytes.Equal(redacted, input) {
		t.Errorf("clean content was modified:\n  got:  %q\n  want: %q", redacted, input)
	}
}

// TestScanReport_DataUnmodifiedFindingsPopulated verifies that ScanReport
// returns findings without altering the input bytes.
func TestScanReport_DataUnmodifiedFindingsPopulated(t *testing.T) {
	input := []byte("ACCESS_KEY_ID=AKIA234567ABCDEF2345\nregion=us-east-1\n")

	findings, err := scan.ScanReport("env", input)
	if err != nil {
		t.Fatalf("ScanReport: unexpected error: %v", err)
	}

	if len(findings) == 0 {
		t.Fatal("expected at least one finding, got none")
	}

	// Rule ID must be present.
	found := false
	for _, f := range findings {
		if f.Type == "aws-access-token" {
			found = true
		}
	}
	if !found {
		t.Errorf("expected finding with Type %q; got: %+v", "aws-access-token", findings)
	}

	// Original data must be byte-for-byte identical.
	if string(input) != "ACCESS_KEY_ID=AKIA234567ABCDEF2345\nregion=us-east-1\n" {
		t.Errorf("ScanReport modified the input data: %q", input)
	}

	// The raw key must still be present in input (not redacted).
	if !bytes.Contains(input, []byte("AKIA234567ABCDEF2345")) {
		t.Errorf("ScanReport unexpectedly removed the raw key from input data")
	}
}

// TestScanReport_CleanContentReturnsNilFindings verifies that clean content
// produces no findings and the error is nil.
func TestScanReport_CleanContentReturnsNilFindings(t *testing.T) {
	input := []byte(`{"theme": "dark"}`)

	findings, err := scan.ScanReport("settings.json", input)
	if err != nil {
		t.Fatalf("ScanReport: unexpected error: %v", err)
	}
	if len(findings) != 0 {
		t.Errorf("expected no findings for clean content, got: %+v", findings)
	}
}

// TestScanReport_FindingOffsetMatchesSecret verifies that StartByte/EndByte in the
// returned Finding correctly delimit the secret within the original data.
func TestScanReport_FindingOffsetMatchesSecret(t *testing.T) {
	const key = "AKIA234567ABCDEF2345"
	input := []byte("ACCESS_KEY_ID=" + key)

	findings, err := scan.ScanReport("env", input)
	if err != nil {
		t.Fatalf("ScanReport: %v", err)
	}
	if len(findings) == 0 {
		t.Fatal("expected findings, got none")
	}

	f := findings[0]
	if f.StartByte < 0 || f.EndByte > len(input) || f.StartByte >= f.EndByte {
		t.Fatalf("finding offsets out of range: start=%d end=%d len=%d", f.StartByte, f.EndByte, len(input))
	}

	extracted := string(input[f.StartByte:f.EndByte])
	if extracted != key {
		t.Errorf("extracted secret %q != expected %q using offsets [%d:%d]", extracted, key, f.StartByte, f.EndByte)
	}
}

// TestScan_IdempotentOnAlreadyRedactedContent verifies that scanning content
// that already contains a redaction placeholder does not produce additional
// redactions or double-wrap the placeholder.
func TestScan_IdempotentOnAlreadyRedactedContent(t *testing.T) {
	// Start with a raw finding, redact it, then scan the redacted output again.
	original := []byte("ACCESS_KEY_ID=AKIA234567ABCDEF2345")

	firstPass, _, err := scan.Scan("settings.json", original)
	if err != nil {
		t.Fatalf("first Scan: %v", err)
	}

	secondPass, findings2, err := scan.Scan("settings.json", firstPass)
	if err != nil {
		t.Fatalf("second Scan: %v", err)
	}

	// The second scan should find nothing new (the placeholder itself is not a secret).
	if len(findings2) != 0 {
		t.Errorf("second scan found unexpected findings in already-redacted content: %+v", findings2)
	}

	// The output should be unchanged from the first pass.
	if !bytes.Equal(secondPass, firstPass) {
		t.Errorf("second scan changed already-redacted content:\n  got:  %q\n  want: %q", secondPass, firstPass)
	}
}

// TestScan_RedactsDuplicateIdenticalSecrets verifies that when the exact same
// secret value appears multiple times in a file, every occurrence is redacted
// without corrupting surrounding text.
func TestScan_RedactsDuplicateIdenticalSecrets(t *testing.T) {
	const key = "AKIA234567ABCDEF2345"
	input := []byte("FIRST=" + key + "\nMIDDLE=keep-me\nSECOND=" + key + "\n")

	redacted, findings, err := scan.Scan("env", input)
	if err != nil {
		t.Fatalf("Scan: %v", err)
	}
	if len(findings) < 2 {
		t.Fatalf("expected at least 2 findings for duplicate secret, got %d: %+v", len(findings), findings)
	}
	if bytes.Contains(redacted, []byte(key)) {
		t.Errorf("redacted output still contains raw secret: %q", redacted)
	}
	want := "FIRST=<REDACTED:aws-access-token>\nMIDDLE=keep-me\nSECOND=<REDACTED:aws-access-token>\n"
	if string(redacted) != want {
		t.Errorf("redacted mismatch:\n  got:  %q\n  want: %q", string(redacted), want)
	}
}

// TestScan_ConcurrentSafe verifies cached detector initialization and scanning
// are race-free under concurrent calls.
func TestScan_ConcurrentSafe(t *testing.T) {
	input := []byte("ACCESS_KEY_ID=AKIA234567ABCDEF2345\n")
	done := make(chan error, 8)
	for range 8 {
		go func() {
			_, _, err := scan.Scan("env", input)
			done <- err
		}()
	}
	for range 8 {
		if err := <-done; err != nil {
			t.Errorf("concurrent Scan failed: %v", err)
		}
	}
}
