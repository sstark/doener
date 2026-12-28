package main

import (
	"bufio"
	"context"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	"github.com/sstark/doener/internal/config"
	"github.com/sstark/doener/internal/engine"
	"github.com/sstark/doener/internal/identify"
	"github.com/sstark/doener/internal/job"
	"github.com/sstark/doener/internal/version"
)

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

func rootCommand() *cobra.Command {
	cobra.EnableCommandSorting = false
	var path string // of the configuration

	const about = "doener archives DVDs, Blu-rays and audio CDs, unattended."
	const jobs, example = "A <job> is any unique part of its ID or of its title,", "e.g. 1509 or inception."
	root := &cobra.Command{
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
	}
	root.PersistentFlags().StringVar(&path, "config", "", "configuration file (default "+config.DefaultPath()+")")
	_ = root.MarkPersistentFlagFilename("config", "toml")
	root.AddGroup(&cobra.Group{ID: "discs", Title: "Discs:"}, &cobra.Group{ID: "jobs", Title: "Jobs:"}, &cobra.Group{ID: "setup", Title: "Setup:"})
	root.SetHelpCommandGroupID("setup")
	root.SetCompletionCommandGroupID("setup")

	add := func(group string, c *cobra.Command, run func(a *app, cmd *cobra.Command, args []string) error) *cobra.Command {
		c.GroupID = group
		if c.ValidArgsFunction == nil {
			c.ValidArgsFunction = cobra.NoFileCompletions
		}
		c.RunE = func(cmd *cobra.Command, args []string) error {
			a, err := newApp(path)
			if err != nil {
				return err
			}
			return run(a, cmd, args)
		}
		root.AddCommand(c)
		return c
	}
	// forJob adds a command that takes exactly one job. offered tells which
	// jobs are worth suggesting.
	forJob := func(name, short string, offered func(*job.Job) bool, run func(*app, *job.Job) error, aliases ...string) {
		add("jobs", &cobra.Command{Use: name + " <job>", Aliases: aliases, Short: short, ValidArgsFunction: completeJob(&path, offered),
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

	var once, force, all bool
	run := add("discs", &cobra.Command{Use: "run", Short: "Rip disc after disc", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			e, err := engine.New(a.config, a.store)
			if err != nil {
				return err
			}
			e.Force = force
			if isTerminal(os.Stdout) {
				fmt.Println(banner())
			}
			ctx, stop := interruptible(cmd)
			defer stop()
			return e.Run(ctx, once)
		})
	run.Flags().BoolVar(&once, "once", false, "stop after the current disc")
	run.Flags().BoolVar(&force, "force", false, "also rip discs that were archived before")
	add("discs", &cobra.Command{Use: "process", Short: "Work off the queue without touching the drives", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			e, err := engine.New(a.config, a.store)
			if err != nil {
				return err
			}
			ctx, stop := interruptible(cmd)
			defer stop()
			return e.Process(ctx)
		})

	status := add("jobs", &cobra.Command{Use: "status", Short: "List the jobs", Args: cobra.NoArgs},
		func(a *app, _ *cobra.Command, _ []string) error { return a.status(all) })
	status.Flags().BoolVar(&all, "all", false, "include finished jobs")
	add("jobs", &cobra.Command{Use: "questions", Short: "Show the open questions", Args: cobra.NoArgs},
		func(a *app, _ *cobra.Command, _ []string) error { return a.questions() })
	answer := add("jobs", &cobra.Command{Use: "answer [job [answer]]", Short: "Answer questions, interactively if no answer is given",
		Long: "Answer questions, interactively if no answer is given.\n\nWhich versions and languages of a video to keep can be changed until its encoding\nstarts: doener answer <job> asks again.\n\n" +
			"A plain number selects from the list of choices. What else is possible depends on\nthe question; enter ? when asked, or use the completion of the shell.",
		Example: "  doener answer                          go through all open questions\n" +
			"  doener answer inception 2              choose number 2 of the list\n" +
			"  doener answer inception keep 1, 3      keep versions 1 and 3 of the list\n" +
			"  doener answer inception keep 1, 2=Uncut\n" +
			"                                         keep versions 1 and 2, and put \"Uncut\" into\n" +
			"                                         the file name of number 2\n" +
			"  doener answer inception keep de, en    keep the audio in German and English",
		ValidArgsFunction: completeAnswer(&path)},
		func(a *app, _ *cobra.Command, args []string) error { return a.answer(args) })
	answer.Flags().SetInterspersed(false) // the answer is free text
	forJob("show", "Show everything about a job", func(*job.Job) bool { return true },
		func(a *app, j *job.Job) error { a.show(j); return nil })
	forJob("check-episodes", "Compare the episodes of a job with their dialogue and credits", func(j *job.Job) bool { return identify.Checkable(j) == nil },
		(*app).checkEpisodes)
	add("jobs", &cobra.Command{Use: "publish [job]", Short: "Move finished jobs to the library, if auto_publish is off", Args: cobra.MaximumNArgs(1),
		ValidArgsFunction: completeJob(&path, func(j *job.Job) bool { return j.State == job.Prepared && !j.Publish })},
		func(a *app, _ *cobra.Command, args []string) error { return a.publish(args) })
	forJob("retry", "Identify or file a job again, or get titles that are missing", func(j *job.Job) bool { return checkRetry(j) == nil }, (*app).retry)
	forJob("extras", "Get the making-ofs etc. of a movie or show that were left out",
		func(j *job.Job) bool { return checkExtras(j) == nil && !j.Extras }, (*app).extras, "mitalles")
	forJob("undo", "Take a job back out of the library and ask what it is", func(j *job.Job) bool { return j.State == job.Done }, (*app).undo)
	forJob("clean", "Delete what is left of a job in the staging area",
		func(j *job.Job) bool { return checkClean(j) == nil && (j.State != job.Done || len(leftovers(j)) > 0) }, (*app).clean)

	add("setup", &cobra.Command{Use: "doctor", Short: "Check the setup", Args: cobra.NoArgs},
		func(a *app, cmd *cobra.Command, _ []string) error {
			ctx, stop := interruptible(cmd)
			defer stop()
			return a.doctor(ctx)
		})
	root.AddCommand(&cobra.Command{Use: "version", Short: "Print the version", GroupID: "setup", Args: cobra.NoArgs, ValidArgsFunction: cobra.NoFileCompletions,
		Run: func(*cobra.Command, []string) { fmt.Println("doener", version.String()) }})
	configPath := func() string {
		if path != "" {
			return path
		}
		return config.DefaultPath()
	}
	conf := &cobra.Command{Use: "config", Short: "Print the path of the configuration file", GroupID: "setup", Args: cobra.NoArgs,
		Run: func(*cobra.Command, []string) { fmt.Println(configPath()) }}
	conf.AddCommand(&cobra.Command{Use: "init", Short: "Create the configuration file", Args: cobra.NoArgs, ValidArgsFunction: cobra.NoFileCompletions,
		RunE: func(*cobra.Command, []string) error { return initConfig(configPath()) }})
	root.AddCommand(conf)
	return root
}

// What a command can be used for. The completion offers nothing else.

func checkRetry(j *job.Job) error {
	switch {
	case j.State == job.Done && len(j.Missing()) > 0:
		return nil
	case j.State == job.Ripping || j.State == job.Done:
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	case len(j.Files) == 0:
		return errors.New("nothing was ripped; insert the disc again")
	}
	return nil
}

func checkExtras(j *job.Job) error {
	switch {
	case j.Kind != job.Video || j.State == job.Failed:
		return errors.New("this is no movie or show")
	case j.Identity == nil:
		return errors.New("I don't know yet what it is, see: doener status")
	case j.State == job.Done && len(j.LeftOut) == 0:
		return errors.New("there are no further extras")
	}
	return nil
}

func checkClean(j *job.Job) error {
	if j.State == job.Ripping || j.State == job.Ready || j.State == job.Prepared && j.Publish {
		return fmt.Errorf("job %s is %s", j.ID, j.State)
	}
	return nil
}
