// Package i18n selects Core-generated text for the language of the parent Mac app.
// Standalone CLI invocations keep their original default.
package i18n

import "os"

func English() bool { return os.Getenv("MARRO_LANGUAGE") == "en" }

func Text(zh, en string) string {
	if English() {
		return en
	}
	return zh
}
