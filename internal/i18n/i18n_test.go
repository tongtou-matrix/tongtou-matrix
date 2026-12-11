package i18n

import (
	"encoding/json"
	"strings"
	"testing"

	"github.com/tongtou-matrix/tongtou-matrix/locales"
)

func TestLocaleParityAndFallback(t *testing.T) {
	enRaw, err := locales.FS.ReadFile("en.json")
	if err != nil {
		t.Fatalf("read en.json: %v", err)
	}
	zhRaw, err := locales.FS.ReadFile("zh-CN.json")
	if err != nil {
		t.Fatalf("read zh-CN.json: %v", err)
	}
	var enMap, zhMap map[string]string
	if err := json.Unmarshal(enRaw, &enMap); err != nil {
		t.Fatalf("unmarshal en: %v", err)
	}
	if err := json.Unmarshal(zhRaw, &zhMap); err != nil {
		t.Fatalf("unmarshal zh: %v", err)
	}
	for k, v := range enMap {
		zv, ok := zhMap[k]
		if !ok {
			t.Fatalf("key %q missing in zh-CN.json", k)
		}
		if strings.Count(v, "%s") != strings.Count(zv, "%s") {
			t.Fatalf("placeholder count mismatch for key %q: en=%q zh=%q", k, v, zv)
		}
	}
	for k := range zhMap {
		if _, ok := enMap[k]; !ok {
			t.Fatalf("extra key %q in zh-CN.json missing in en.json", k)
		}
	}

	zhCat, err := Load("zh_CN.UTF-8")
	if err != nil || zhCat.Locale != "zh-CN" {
		t.Fatalf("expected zh-CN, got %+v err=%v", zhCat, err)
	}
	if got := zhCat.T("nonexistent.key"); got != "[missing:nonexistent.key]" {
		t.Fatalf("unexpected missing key output: %q", got)
	}
	enCat, err := Load("fr-FR")
	if err != nil || enCat.Locale != "en" {
		t.Fatalf("unknown locale must fallback to en, got %+v err=%v", enCat, err)
	}
}
