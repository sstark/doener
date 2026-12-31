// Package cli has the commands. Each has its own file, named like the command.
package cli

import (
	"bufio"
	"context"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/job"
)

type app struct {
	config *config.Config
	store  *job.Store
	in     *bufio.Reader
	out    io.Writer // of status and show
	now    func() time.Time
}

func newApp(path string) (*app, error) {
	explicit := path != ""
	if !explicit {
		path = config.DefaultPath()
	}
	c, err := config.Load(path, explicit)
	if err != nil {
		return nil, err
	}
	s, err := job.Open(c.StateDir)
	if err != nil {
		return nil, err
	}
	return &app{config: c, store: s, in: bufio.NewReader(os.Stdin), out: os.Stdout, now: time.Now}, nil
}

// interruptible ends the context with Ctrl-C or when the service is stopped.
func interruptible(cmd *cobra.Command) (context.Context, context.CancelFunc) {
	return signal.NotifyContext(cmd.Context(), os.Interrupt, syscall.SIGTERM)
}

// Run executes the command that the program was started with.
func Run() error { return rootCommand().Execute() }

// builder puts the commands together.
type builder struct {
	root *cobra.Command
	path string // of the configuration, "" = default
}

func rootCommand() *cobra.Command {
	cobra.EnableCommandSorting = false

	const about = "doener archives DVDs, Blu-rays and audio CDs, unattended."
	const jobs, example = "A <job> is any unique part of its ID or of its title,", "e.g. 1509 or inception."
	b := &builder{root: &cobra.Command{
		Use:           "doener",
		Short:         "Archives DVDs, Blu-rays and audio CDs, unattended",
		Long:          about + "\n\n" + jobs + " " + example,
		Args:          cobra.NoArgs,
		SilenceUsage:  true,
		SilenceErrors: true,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// In two lines, so that it fits into 80 columns next to the logo
			fmt.Println(banner("", about, "", jobs, example))
			fmt.Print(cmd.UsageString())
			return nil
		},
	}}
	b.root.PersistentFlags().StringVar(&b.path, "config", "", "configuration file (default "+config.DefaultPath()+")")
	_ = b.root.MarkPersistentFlagFilename("config", "toml")
	b.root.AddGroup(&cobra.Group{ID: "discs", Title: "Discs:"}, &cobra.Group{ID: "jobs", Title: "Jobs:"}, &cobra.Group{ID: "setup", Title: "Setup:"})
	b.root.SetHelpCommandGroupID("setup")
	b.root.SetCompletionCommandGroupID("setup")

	// In the order of the help
	b.addRun()
	b.addProcess()

	b.addStatus()
	b.addQuestions()
	b.addAnswer()
	b.addShow()
	b.addReport()
	b.addReplay()
	b.addCheckEpisodes()
	b.addPublish()
	b.addRetry()
	b.addExtras()
	b.addUndo()
	b.addClean()

	b.addDoctor()
	b.addVersion()
	b.addConfig()
	return b.root
}

// add adds a command that needs the configuration and the jobs.
func (b *builder) add(group string, c *cobra.Command, run func(a *app, cmd *cobra.Command, args []string) error) *cobra.Command {
	c.GroupID = group
	if c.ValidArgsFunction == nil {
		c.ValidArgsFunction = cobra.NoFileCompletions
	}
	c.RunE = func(cmd *cobra.Command, args []string) error {
		a, err := newApp(b.path)
		if err != nil {
			return err
		}
		return run(a, cmd, args)
	}
	b.root.AddCommand(c)
	return c
}

// forJob adds a command that takes exactly one job. offered tells which jobs
// the command can be used for; the completion offers nothing else.
func (b *builder) forJob(name, short string, offered func(*job.Job) bool, run func(*app, *job.Job) error, aliases ...string) *cobra.Command {
	return b.add("jobs", &cobra.Command{Use: name + " <job>", Aliases: aliases, Short: short, ValidArgsFunction: completeJob(&b.path, offered),
		Args: func(cmd *cobra.Command, args []string) error {
			if len(args) != 1 {
				return fmt.Errorf("usage: %s", cmd.UseLine())
			}
			return nil
		}}, func(a *app, _ *cobra.Command, args []string) error {
		j, err := a.store.Find(args[0])
		if err != nil {
			return err
		}
		return run(a, j)
	})
}
