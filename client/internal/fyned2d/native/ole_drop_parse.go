package native

import "strings"

// SplitNulSeparatedStrings splits a NUL-separated UTF-8 string list and drops empty entries.
func SplitNulSeparatedStrings(raw string) []string {
	if raw == "" {
		return nil
	}
	parts := strings.Split(raw, "\x00")
	out := make([]string, 0, len(parts))
	for _, p := range parts {
		if p != "" {
			out = append(out, p)
		}
	}
	if len(out) == 0 {
		return nil
	}
	return out
}
