package media

import (
	"golang.org/x/text/language"
	"golang.org/x/text/language/display"
)

// Matroska uses the bibliographic ISO 639-2 codes where there are two.
var bibliographic = map[string]string{"alb": "sq", "arm": "hy", "baq": "eu", "bur": "my", "chi": "zh", "cze": "cs",
	"dut": "nl", "fre": "fr", "geo": "ka", "ger": "de", "gre": "el", "ice": "is", "mac": "mk", "mao": "mi", "may": "ms",
	"per": "fa", "rum": "ro", "slo": "sk", "tib": "bo", "wel": "cy"}

// Language brings a language code or tag to its shortest form, e.g. ger and
// de-DE to de. It returns "" if the language is unknown or undefined.
func Language(code string) string {
	if s, ok := bibliographic[code]; ok {
		return s
	}
	t, err := language.Parse(code)
	if err != nil {
		return ""
	}
	b, confidence := t.Base()
	if s := b.String(); confidence == language.Exact && s != "und" && s != "zxx" && s != "mul" {
		return s
	}
	return ""
}

// LanguageName returns the English name.
func LanguageName(code string) string {
	if t, err := language.Parse(code); err == nil {
		if n := display.English.Languages().Name(t); n != "" {
			return n
		}
	}
	return code
}
