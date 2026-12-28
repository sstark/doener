// Command doener archives a stack of discs, unattended.
package main

import (
	"bufio"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
)

func main() {
	if err := rootCommand().Execute(); err != nil {
		fmt.Fprintln(os.Stderr, "doener:", err)
		os.Exit(1)
	}
}

type app struct {
	config *config.Config
	store  *job.Store
	in     *bufio.Reader
	out    io.Writer // of status and show
	now    func() time.Time
}

func initConfig(path string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	// 0600: it may hold the TMDB key.
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(config.Example); err != nil {
		return err
	}
	fmt.Println("created", path)
	return f.Close()
}
