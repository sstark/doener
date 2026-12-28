package cli

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/version"
)

func (b *builder) addVersion() {
	b.root.AddCommand(&cobra.Command{Use: "version", Short: "Print the version", GroupID: "setup", Args: cobra.NoArgs, ValidArgsFunction: cobra.NoFileCompletions,
		Run: func(*cobra.Command, []string) { fmt.Println("doener", version.String()) }})
}
