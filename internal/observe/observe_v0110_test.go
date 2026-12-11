package observe

import (
	"encoding/json"
	"errors"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/internal/redact"
)

func TestV0110_ObserveCrashUsesUnifiedRedact(t *testing.T) {
	secret := "sk-" + "test0123456789abcdef0123"
	path := "/Users/" + "alice/.ssh/id_rsa"
	preview, wire, err := BuildCrashPreview(true, CrashInput{
		AppVersion: "0.1.10-dev", OSArch: "darwin/arm64",
		PanicStackSymbolized: "panic " + secret + " at " + path,
		RedactedErrCode:      "ERR_01",
	})
	if err != nil || preview == nil {
		t.Fatalf("crash preview failed: %v", err)
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(wire, &fields); err != nil || len(fields) != 4 {
		t.Fatalf("unexpected crash schema: %s %v", wire, err)
	}
	for _, name := range []string{"app_version", "os_arch", "panic_stack_symbolized", "redacted_err_code"} {
		if _, ok := fields[name]; !ok {
			t.Fatalf("missing approved field %s", name)
		}
	}
	if strings.Contains(string(wire), secret) || strings.Contains(string(wire), path) {
		t.Fatalf("crash preview leaked raw input: %s", wire)
	}
	if err := redact.VerifyCleanFinalBytes(wire); err != nil {
		t.Fatal(err)
	}
	if _, _, err := BuildCrashPreview(false, CrashInput{PanicStackSymbolized: secret}); !errors.Is(err, ErrCrashReportOptOut) {
		t.Fatalf("opt-out accepted: %v", err)
	}
}
