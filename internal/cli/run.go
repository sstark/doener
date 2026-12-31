package cli

import (
	"fmt"
	"os"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/engine"
)

func (b *builder) addRun() {
	var once, force bool
	c := b.add("discs", &cobra.Command{Use: "run", Short: "Rip disc after disc", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			e, err := engine.New(a.config, a.store)
			if err != nil {
				return err
			}
			e.Force = force
			if isTerminal(os.Stdout) {
				fmt.Println(banner())
			}
			recordLog(e)
			ctx, stop := interruptible(cmd)
			defer stop()
			return e.Run(ctx, once)
		})
	c.Flags().BoolVar(&once, "once", false, "stop after the current disc")
	c.Flags().BoolVar(&force, "force", false, "also rip discs that were archived before")
}
