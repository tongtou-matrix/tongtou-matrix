package brand

import (
	"bytes"
	"os"
	"path/filepath"
	"reflect"
	"testing"
)

func TestBrand_LoadAndResolve(t *testing.T) {
	path := filepath.Join(t.TempDir(), "brand.toml")
	config := "display_name = \"Tongtou Matrix\"\ncli_slug = \"tongtou\"\nconfig_dir = \".tongtou\"\nenv_prefix = \"TONGTOU_\"\nopen_repo_url = \"https://github.com/tongtou-matrix/tongtou-matrix\"\ntrademark_status = \"Tongtou Matrix Contributors\"\nenv_legacy_prefixes = []\n"
	if err := os.WriteFile(path, []byte(config), 0600); err != nil {
		t.Fatal(err)
	}
	c, err := Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(c, DefaultConfig()) {
		t.Fatal(c)
	}
	v, ok := ResolveEnv(c, "TOKEN", func(k string) (string, bool) {
		if k == "TONGTOU_TOKEN" {
			return "current", true
		}
		return "", false
	})
	if !ok || v != "current" {
		t.Fatal(v, ok)
	}
	if _, err := ResolveConfigDir(c, t.TempDir()); err != nil {
		t.Fatal(err)
	}
}
func TestBrand_RoundTripRenameByteIdentical(t *testing.T) {
	d := t.TempDir()
	original := []byte{0, 1, 2, 3, 255}
	if err := os.WriteFile(filepath.Join(d, "old"), original, 0600); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(d, "old", "new"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(d, "old", "new"); err != nil {
		t.Fatal(err)
	}
	if err := Migrate(d, "new", "old"); err != nil {
		t.Fatal(err)
	}
	got, err := os.ReadFile(filepath.Join(d, "old"))
	if err != nil || !bytes.Equal(got, original) {
		t.Fatal(err, got)
	}
}
