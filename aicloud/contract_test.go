// Copyright 2026 Sneat.app

package aicloud

import (
	"bufio"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// The fixtures are an exact copy of datatug/backend's contract at the source
// revision named in README. A change to the source is adopted deliberately.
func TestContractFixturesMatchChecksums(t *testing.T) {
	dir := filepath.Join("testdata", "contract")
	manifest, err := os.ReadFile(filepath.Join(dir, "CHECKSUMS"))
	if err != nil {
		t.Fatal(err)
	}
	seen := map[string]bool{}
	scan := bufio.NewScanner(strings.NewReader(string(manifest)))
	for scan.Scan() {
		fields := strings.Fields(scan.Text())
		if len(fields) != 2 || seen[fields[1]] || filepath.Base(fields[1]) != fields[1] {
			t.Fatalf("invalid checksum entry: %q", scan.Text())
		}
		seen[fields[1]] = true
		content, err := os.ReadFile(filepath.Join(dir, fields[1]))
		if err != nil {
			t.Fatal(err)
		}
		sum := sha256.Sum256(content)
		if hex.EncodeToString(sum[:]) != fields[0] {
			t.Errorf("fixture %s differs from the adopted contract", fields[1])
		}
		if !jsontext.Value(content).IsValid() {
			t.Errorf("fixture %s is not JSON", fields[1])
		}
	}
	if err := scan.Err(); err != nil {
		t.Fatal(err)
	}
	files, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, file := range files {
		if file.Name() != "CHECKSUMS" && !seen[file.Name()] {
			t.Errorf("fixture %s has no checksum", file.Name())
		}
	}
}

func TestContractRefusalsCarryMonthlyFigures(t *testing.T) {
	for _, name := range []string{"refusal-unverified.json", "refusal-model-class.json", "refusal-too-large.json", "refusal-quota-monthly-weight.json"} {
		t.Run(name, func(t *testing.T) {
			content, err := os.ReadFile(filepath.Join("testdata", "contract", name))
			if err != nil {
				t.Fatal(err)
			}
			var body struct {
				Limit map[string]jsontext.Value `json:"limit"`
			}
			if err := json.Unmarshal(content, &body); err != nil {
				t.Fatal(err)
			}
			for _, field := range []string{"used", "limit", "left", "upgradeUrl"} {
				if _, ok := body.Limit[field]; !ok {
					t.Errorf("contract refusal is missing %s", field)
				}
			}
		})
	}
}
