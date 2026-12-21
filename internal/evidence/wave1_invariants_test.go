package evidence

import (
	"errors"
	"testing"
)

func TestWaveMut01(t *testing.T) {
	key := `"schema_ver":"` + SchemaVerV2 + `"`
	if v, err := scanTopLevelSchemaVer([]byte("{" + key + "}")); err != nil || v != SchemaVerV2 {
		t.Fatal("valid version rejected")
	}
	if _, err := scanTopLevelSchemaVer([]byte("{" + key + "," + key + "}")); !errors.Is(err, ErrUnknownSchemaVersion) {
		t.Fatal("MUT-01 duplicate schema version")
	}
}

func TestWaveMut02(t *testing.T) {
	doc := `{"schema_ver":"` + SchemaVerV2 + `"} `
	if v, err := scanTopLevelSchemaVer([]byte(doc)); err != nil || v != SchemaVerV2 {
		t.Fatal("valid document rejected")
	}
	if _, err := scanTopLevelSchemaVer([]byte(doc + "{}")); !errors.Is(err, ErrInvalidManifest) {
		t.Fatal("MUT-02 trailing document")
	}
}

func TestWaveMut03(t *testing.T) {
	var m EvidenceManifestV2
	var r RecomputedVerdictV2
	if !verdictsMatch(m, r) {
		t.Fatal("identical verdicts rejected")
	}
	m.OfficialPass = true
	if verdictsMatch(m, r) {
		t.Fatal("MUT-03 unsubstantiated official pass")
	}
}
