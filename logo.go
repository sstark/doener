package main

import (
	_ "embed"
	"os"
	"regexp"
	"strings"
	"unicode/utf8"

	"golang.org/x/sys/unix"
)

const logo = "" +
	"    \x1b[38;5;203m● \x1b[0m\n" +
	"  \x1b[38;5;255m▀▀▀▀▀ \x1b[0m\n" +
	"  \x1b[38;5;166m▜███▛ \x1b[0m\n" +
	"   \x1b[38;5;208m▜█▛ \x1b[0m\n" +
	"    \x1b[38;5;252m┃ \x1b[0m\n"

// logoPicture is assets/doener.svg as a picture.
//
//go:embed assets/doener.png
var logoPicture []byte

var escapes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// banner returns the logo with text to the right of it, one string per line, in
// color if the terminal wants it.
func banner(text ...string) string {
	const width = 10 // of the logo and the gap
	var b strings.Builder
	for i, l := range strings.Split(strings.TrimSuffix(logo, "\n"), "\n") {
		plain := escapes.ReplaceAllString(l, "")
		if os.Getenv("NO_COLOR") != "" || !isTerminal(os.Stdout) {
			l = plain
		}
		if i < len(text) && text[i] != "" {
			l += strings.Repeat(" ", width-utf8.RuneCountInString(plain)) + text[i]
		}
		b.WriteString(l + "\n")
	}
	return b.String()
}
