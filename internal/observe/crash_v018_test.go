package observe

import (
	"strings"
	"testing"
)

func TestV018_AUDA10_CrashRedaction(t *testing.T) {
	secret := "-----BEGIN RSA " + "PRIVATE KEY-----\nABCDEF\n-----END RSA PRIVATE KEY-----"
	preview, wire, err := BuildCrashPreview(true, CrashInput{PanicStackSymbolized: secret + " Bearer abcdef123456 /Users/" + "alice/.ssh/id_rsa"})
	if err != nil || preview == nil {
		t.Fatal(err)
	}
	for _, forbidden := range []string{"PRIVATE KEY", "ABCDEF", "abcdef123456", "/Users/alice", "id_rsa"} {
		if strings.Contains(string(wire), forbidden) {
			t.Fatalf("unredacted crash field %q", forbidden)
		}
	}
}
