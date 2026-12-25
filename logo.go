package main

import (
	"os"
	"regexp"

	"golang.org/x/sys/unix"
)

const logo = "" +
	"    \x1b[38;5;203m● \x1b[0m\n" +
	"  \x1b[38;5;255m▀▀▀▀▀ \x1b[0m\n" +
	"  \x1b[38;5;166m▜███▛ \x1b[0m\n" +
	"   \x1b[38;5;208m▜█▛ \x1b[0m\n" +
	"    \x1b[38;5;252m┃ \x1b[0m\n"

var escapes = regexp.MustCompile(`\x1b\[[0-9;]*m`)

func isTerminal(f *os.File) bool {
	_, err := unix.IoctlGetTermios(int(f.Fd()), unix.TCGETS)
	return err == nil
}

// banner returns the logo, in color if the terminal wants it.
func banner() string {
	if os.Getenv("NO_COLOR") != "" || !isTerminal(os.Stdout) {
		return escapes.ReplaceAllString(logo, "")
	}
	return logo
}
