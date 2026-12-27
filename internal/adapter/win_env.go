package adapter

import (
	"runtime"
	"strings"
)

// MergeCLIEnv preserves the first spelling of each key (notably Path) and
// applies the last value. Only Windows treats key names as case-insensitive.
func MergeCLIEnv(base []string, extra ...string) []string {
	return mergeCLIEnv(runtime.GOOS == "windows", base, extra)
}

func mergeCLIEnv(windows bool, base, extra []string) []string {
	out := make([]string, 0, len(base)+len(extra))
	seen := make(map[string]int, cap(out))
	for _, env := range [][]string{base, extra} {
		for _, entry := range env {
			key, value, ok := splitCLIEnv(entry)
			if !ok {
				continue
			}
			if windows {
				key = strings.ToLower(key)
			}
			if i, exists := seen[key]; exists {
				first, _, _ := splitCLIEnv(out[i])
				out[i] = first + "=" + value
				continue
			}
			seen[key] = len(out)
			out = append(out, entry)
		}
	}
	return out
}

func splitCLIEnv(entry string) (string, string, bool) {
	// Windows drive entries such as =C:=C:\work have a leading '=' in the key.
	if strings.HasPrefix(entry, "=") {
		key, value, ok := strings.Cut(entry[1:], "=")
		return "=" + key, value, ok
	}
	return strings.Cut(entry, "=")
}
