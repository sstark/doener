package cli

import (
	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/engine"
)

func (b *builder) addProcess() {
	b.add("discs", &cobra.Command{Use: "process", Short: "Work off the queue without touching the drives", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			e, err := engine.New(a.config, a.store)
			if err != nil {
				return err
			}
			recordLog(e)
			ctx, stop := interruptible(cmd)
			defer stop()
			return e.Process(ctx)
		})
}
