package jsonc

import (
	"bytes"
	"strings"
)

func Strip(input []byte) []byte {
	// Keep byte offsets so the same validated tokens can locate edits in the native document.
	result := bytes.Clone(input)
	quoted, escaped := false, false
	for i := 0; i < len(input); i++ {
		b := input[i]
		if quoted {
			if escaped {
				escaped = false
			} else if b == '\\' {
				escaped = true
			} else if b == '"' {
				quoted = false
			}
			continue
		}
		if b == '/' && i+1 < len(input) {
			switch input[i+1] {
			case '/':
				for i < len(input) && input[i] != '\n' {
					result[i] = ' '
					i++
				}
				continue
			case '*':
				result[i], result[i+1] = ' ', ' '
				i += 2
				for i+1 < len(input) && (input[i] != '*' || input[i+1] != '/') {
					if input[i] != '\n' && input[i] != '\r' {
						result[i] = ' '
					}
					i++
				}
				if i+1 >= len(input) {
					return input
				}
				result[i], result[i+1] = ' ', ' '
				i++
				continue
			}
		}
		if b == '"' {
			quoted = true
		}
		if b == '}' || b == ']' {
			for j := i - 1; j >= 0; j-- {
				if result[j] == ',' {
					result[j] = ' '
					break
				}
				if !strings.ContainsRune(" \t\r\n", rune(result[j])) {
					break
				}
			}
		}
	}
	return result
}
