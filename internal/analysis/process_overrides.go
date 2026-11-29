package analysis

import (
	"fmt"
	"strings"
)

// ProcessOverrideKeys decodes a Bambu different_settings_to_system group.
func ProcessOverrideKeys(input string) (map[string]bool, error) {
	keys := map[string]bool{}
	for rest := input; ; {
		rest = strings.TrimLeft(rest, " \t")
		if rest == "" {
			return keys, nil
		}
		if rest[0] == '"' {
			var key strings.Builder
			closed := false
			for i := 1; i < len(rest); i++ {
				c := rest[i]
				if c == '"' {
					rest = strings.TrimLeft(rest[i+1:], " \t")
					closed = true
					break
				}
				if c == '\\' {
					i++
					if i == len(rest) {
						break
					}
					c = rest[i]
					if c == 'r' {
						c = '\r'
					} else if c == 'n' {
						c = '\n'
					}
				}
				key.WriteByte(c)
			}
			if !closed || (rest != "" && rest[0] != ';') {
				return nil, fmt.Errorf("invalid escaped process override list")
			}
			keys[key.String()] = true
			if rest == "" {
				return keys, nil
			}
			rest = rest[1:]
		} else {
			word, tail, more := strings.Cut(rest, ";")
			keys[word] = true
			if !more {
				return keys, nil
			}
			rest = tail
		}
	}
}
