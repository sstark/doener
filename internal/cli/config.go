package cli

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/config"
)

func (b *builder) addConfig() {
	path := func() string {
		if b.path != "" {
			return b.path
		}
		return config.DefaultPath()
	}
	c := &cobra.Command{Use: "config", Short: "Print the path of the configuration file", GroupID: "setup", Args: cobra.NoArgs,
		Run: func(*cobra.Command, []string) { fmt.Println(path()) }}
	c.AddCommand(&cobra.Command{Use: "init", Short: "Create the configuration file", Args: cobra.NoArgs, ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(*cobra.Command, []string) error { return initConfig(path()) }})
	b.root.AddCommand(c)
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
