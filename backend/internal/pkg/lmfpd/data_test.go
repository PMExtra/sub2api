package lmfpd

import (
	"crypto/sha256"
	"encoding/json"
	"fmt"
	"math"
	"os"
	"testing"
)

// Subset of the matching SDK's conformance cases. Compare calibrated scores
// independently of formatting or small floating-point differences.
func TestBundledDetector(t *testing.T) {
	if fmt.Sprintf("%x", sha256.Sum256(weights)) != "fcb574e118f6ed1a5d60594284125d9fa9c69ff1dc286b7b94fd7bf162646fd2" {
		t.Fatal("unexpected detector")
	}
	d, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile("conformance.json")
	if err != nil {
		t.Fatal(err)
	}
	var cases []struct {
		Outputs              []Output
		Decision, Prediction string
		Probability          *float64
	}
	if err = json.Unmarshal(raw, &cases); err != nil {
		t.Fatal(err)
	}
	for _, c := range cases {
		a, err := d.Analyze(c.Outputs, false)
		if err != nil {
			t.Fatal(err)
		}
		if a.Decision != c.Decision || a.Prediction != c.Prediction || (a.Probability == nil) != (c.Probability == nil) || c.Probability != nil && math.Abs(*a.Probability-*c.Probability) > 1e-6 {
			t.Errorf("unexpected %s result %+v", c.Decision, a)
		}
	}
}
