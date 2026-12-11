package protocol

import (
	"strings"
	"testing"
	"time"
)

func TestEnvelopeValidate(t *testing.T) {
	valid := Envelope{
		SchemaVersion: SchemaVersion,
		EnvelopeID:    "env-12345678",
		TaskID:        "task-01",
		StageID:       "stage-01",
		FromSeat:      "agy",
		ToSeat:        "codex",
		Kind:          "brief",
		DataClass:     DataClassP0,
		Summary:       "short summary",
		CreatedAt:     time.Now().UTC(),
	}
	if err := valid.Validate(); err != nil {
		t.Fatalf("valid envelope rejected: %v", err)
	}
	for _, field := range []string{"EnvelopeID", "TaskID", "StageID", "FromSeat", "ToSeat"} {
		t.Run("whitespace_"+field, func(t *testing.T) {
			blank := valid
			switch field {
			case "EnvelopeID":
				blank.EnvelopeID = "        "
			case "TaskID":
				blank.TaskID = " \t "
			case "StageID":
				blank.StageID = " \n "
			case "FromSeat":
				blank.FromSeat = " \r "
			case "ToSeat":
				blank.ToSeat = "   "
			}
			if err := blank.Validate(); err == nil {
				t.Fatalf("%s must reject whitespace-only value", field)
			}
		})
	}

	p3 := valid
	p3.DataClass = DataClassP3
	if err := p3.Validate(); err == nil {
		t.Fatal("P3 envelope must be rejected")
	}

	big := valid
	big.Summary = strings.Repeat("a", MaxSummaryBytes+1)
	if err := big.Validate(); err == nil {
		t.Fatal("oversized summary must be rejected")
	}
}

func TestEnvelopeRejectsControlCharactersAcrossContractFields(t *testing.T) {
	base := Envelope{SchemaVersion: SchemaVersion, EnvelopeID: "envelope-123", TaskID: "task", StageID: "stage", FromSeat: "agy", ToSeat: "codex", Kind: "brief", DataClass: DataClassP0, Summary: "safe", CreatedAt: time.Now()}
	for _, field := range []string{"EnvelopeID", "TaskID", "StageID", "FromSeat", "ToSeat", "Summary", "ArtifactRef"} {
		bad := base
		switch field {
		case "EnvelopeID":
			bad.EnvelopeID += "\u0001"
		case "TaskID":
			bad.TaskID += "\u0085"
		case "StageID":
			bad.StageID += "\u007f"
		case "FromSeat":
			bad.FromSeat += "\n"
		case "ToSeat":
			bad.ToSeat += "\t"
		case "Summary":
			bad.Summary += "\r"
		case "ArtifactRef":
			bad.ArtifactRef = "path\u0000leaf"
		}
		if err := bad.Validate(); err == nil {
			t.Errorf("%s accepted control character", field)
		}
	}
}
