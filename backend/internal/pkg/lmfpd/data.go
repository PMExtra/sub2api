package lmfpd

import (
	_ "embed"
	"encoding/json"
	"errors"
	"sync"
)

const (
	// dataSchema is bumped when the bundle layout changes; older SDKs then refuse the data instead of misreading it.
	dataSchema     = "lmfpd-data-v1"
	detectorSchema = "shared-detector-v2"
)

type bankModel struct {
	ID            string  `json:"id"`
	DisplayName   string  `json:"display_name"`
	Family        string  `json:"family"`
	FamilyName    string  `json:"family_name"`
	ResponseCount float64 `json:"response_count"`
}

// bank holds the fields scoring reads. bundle.json repeats them at its top level, so it parses as a bank too.
type bank struct {
	BuiltAt string      `json:"built_at"`
	Models  []bankModel `json:"models"`
}

type bundle struct {
	bank
	Schema         any `json:"schema"`
	DetectorSchema any `json:"detector_schema"`
}

func newDetector(b *bank, det *detector) (*Detector, error) {
	matches := b.Models != nil && det.schema == detectorSchema && b.BuiltAt == det.bankBuiltAt &&
		len(b.Models) == len(det.modelIDs) && len(det.responseCounts) == len(det.modelIDs)
	for i := 0; matches && i < len(b.Models); i++ {
		matches = b.Models[i].ID == det.modelIDs[i] && b.Models[i].ResponseCount == det.responseCounts[i]
	}
	if !matches {
		return nil, errors.New("the reference bank does not match its detector")
	}
	return &Detector{bank: b, detector: det}, nil
}

//go:embed bundle.json
var metadata []byte

//go:embed shared_detector.bin
var weights []byte

// Load decodes the bundled reference bank only on the first fingerprint check.
var Load = sync.OnceValues(func() (*Detector, error) {
	var b bundle
	if err := json.Unmarshal(metadata, &b); err != nil {
		return nil, err
	}
	if b.Schema != dataSchema || b.DetectorSchema != detectorSchema {
		return nil, errors.New("unexpected lmfpd schema")
	}
	det, err := decodeDetector(weights)
	if err != nil {
		return nil, err
	}
	return newDetector(&b.bank, det)
})
