package i18n

import (
	"encoding/json"
	"fmt"
	"strings"

	"github.com/tongtou-matrix/tongtou-matrix/locales"
)

// Catalog holds localized UI strings with automatic fallback to English.
type Catalog struct {
	Locale   string
	messages map[string]string
	fallback map[string]string
}

// Load loads the requested locale (zh-CN or en), falling back cleanly to en.
func Load(lang string) (*Catalog, error) {
	enRaw, err := locales.FS.ReadFile("en.json")
	if err != nil {
		return nil, fmt.Errorf("read en locale: %w", err)
	}
	var enMap map[string]string
	if err := json.Unmarshal(enRaw, &enMap); err != nil {
		return nil, fmt.Errorf("parse en locale: %w", err)
	}

	chosen := "en"
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(lang)), "zh") {
		chosen = "zh-CN"
	}

	if chosen == "en" {
		return &Catalog{Locale: "en", messages: enMap, fallback: enMap}, nil
	}

	zhRaw, err := locales.FS.ReadFile(chosen + ".json")
	if err != nil {
		return &Catalog{Locale: "en", messages: enMap, fallback: enMap}, nil
	}
	var zhMap map[string]string
	if err := json.Unmarshal(zhRaw, &zhMap); err != nil {
		return nil, fmt.Errorf("parse %s locale: %w", chosen, err)
	}
	return &Catalog{Locale: chosen, messages: zhMap, fallback: enMap}, nil
}

// T formats a message by key, returning English fallback with a missing marker if absent.
func (c *Catalog) T(key string, args ...any) string {
	tmpl, ok := c.messages[key]
	if !ok {
		if fb, exists := c.fallback[key]; exists {
			tmpl = "[missing:" + key + "] " + fb
		} else {
			return "[missing:" + key + "]"
		}
	}
	if len(args) == 0 {
		return tmpl
	}
	return fmt.Sprintf(tmpl, args...)
}
