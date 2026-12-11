package observe

import (
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
	"github.com/tongtou-matrix/tongtou-matrix/pkg/protocol"
)

func TestV0114_CrashPreviewP3AndHomeURLRedaction(t *testing.T) {
	raw := "classification P" + "3: confidential"
	_, wire, err := BuildCrashPreview(true, CrashInput{PanicStackSymbolized: raw})
	if err == nil || len(wire) != 0 || strings.Contains(err.Error(), raw) {
		t.Fatalf("P3 leaked: %q %v", wire, err)
	}
	for _, raw := range []string{"/tmp/owner." + "keychain-db", "classification P" + "3: confidential"} {
		_, wire, err := BuildCrashPreview(true, CrashInput{PanicStackSymbolized: raw})
		if err == nil || len(wire) != 0 || strings.Contains(err.Error(), raw) {
			t.Fatalf("forbidden marker leaked: %q %v", wire, err)
		}
	}
	_, wire, err = BuildCrashPreview(true, CrashInput{PanicStackSymbolized: "~/private/file https://user:" + "pass@host/path"})
	if err != nil || strings.Contains(string(wire), "~/private") || strings.Contains(string(wire), "user:pass") {
		t.Fatalf("path or URL leaked: %q %v", wire, err)
	}
	pem := "-----BEGIN RSA " + "PRIVATE KEY-----\nABCDEF\n-----END RSA PRIVATE KEY-----"
	_, wire, err = BuildCrashPreview(true, CrashInput{PanicStackSymbolized: pem})
	if err != nil || redact.VerifyCleanFinalBytes(wire) != nil || redact.ClassifyFragments([]string{string(wire)}, nil) == protocol.DataClassP3 || strings.Contains(string(wire), "ABCDEF") {
		t.Fatalf("PEM survived final wire: %q %v", wire, err)
	}
}
