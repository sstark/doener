package cli

import (
	"fmt"
	"io"
	"log"
	"strings"
	"unicode"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/replay"
)

func (b *builder) addReplay() {
	var live, verbose bool
	c := b.add("jobs", &cobra.Command{Use: "replay <report>...", Short: "Repeat what doener did, from a bug report",
		Long: "Repeat what doener did with a disc, from the file of a bug report and with the code as it\n" +
			"is now: selecting the titles or tracks, identifying the disc, and commenting on the rip.\n\n" +
			"The disc is not needed, and nothing is changed on this computer. The services are not\n" +
			"asked, their answers are in the report. It fails if the result is not what the user\n" +
			"expects, so it can be used to test a fix.",
		Args: cobra.MinimumNArgs(1),
		ValidArgsFunction: func(*cobra.Command, []string, string) ([]string, cobra.ShellCompDirective) {
			return []string{"gz"}, cobra.ShellCompDirectiveFilterFileExt
		}},
		func(a *app, cmd *cobra.Command, args []string) error {
			ctx, stop := interruptible(cmd)
			defer stop()
			// The reports of others may contain anything, but the terminal should not obey it.
			out := plain{a.out}
			o := replay.Options{}
			if live {
				o.Live = a.config
			}
			old := log.Writer()
			defer log.SetOutput(old)
			log.SetOutput(io.Discard)
			if verbose {
				log.SetOutput(out)
			}
			failed := 0
			for i, name := range args {
				if len(args) > 1 {
					if i > 0 {
						fmt.Fprintln(out)
					}
					fmt.Fprintf(out, "══ %s\n", name)
				}
				r, err := replay.Open(name)
				if err == nil {
					err = replay.Run(ctx, r, out, o)
				}
				if ctx.Err() != nil {
					return ctx.Err()
				}
				if len(args) == 1 {
					if err != nil {
						fmt.Fprintln(out)
					}
					return err
				}
				if err != nil {
					failed++
					fmt.Fprintln(out, "\nFAILED:", err)
				}
			}
			if failed > 0 {
				return fmt.Errorf("%d of %d reports failed", failed, len(args))
			}
			return nil
		})
	c.Flags().BoolVar(&live, "live", false, "ask the real services for what is not in the report, with your keys")
	c.Flags().BoolVarP(&verbose, "verbose", "v", false, "show the log")
}

// plain removes control characters.
type plain struct{ io.Writer }

func (p plain) Write(b []byte) (int, error) {
	s := strings.Map(func(r rune) rune {
		if unicode.IsControl(r) && r != '\n' && r != '\t' || unicode.Is(unicode.Cf, r) {
			return -1
		}
		return r
	}, string(b))
	_, err := io.WriteString(p.Writer, s)
	return len(b), err
}
