// Command pint is one front end for Homebrew and MacPorts.
package main

import (
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
)

const version = "0.1.0"

type options struct {
	yes, dry, all, force, purge, greedy, noClean, size, verbose, json, unattended bool
	limit                                                                         int
	kinds                                                                         map[Kind]bool
}

var (
	opt      = options{limit: 25, kinds: map[Kind]bool{}}
	errQuiet = errors.New("") // already explained
)

type command struct {
	names []string
	args  string // what follows the command in help
	help  string
	min   int
	run   func([]string) error
}

var commands []command

func init() {
	none := func(f func() error) func([]string) error { return func([]string) error { return f() } }
	commands = []command{
		{[]string{"se", "search"}, "NAME", "Search every source, best match first", 1, cmdSearch},
		{[]string{"in", "install"}, "NAME...", "Install packages by exact name", 1, cmdInstall},
		{[]string{"rm", "remove", "uninstall"}, "NAME...", "Remove packages and dependencies nothing else needs", 1, cmdRemove},
		{[]string{"up", "update", "upgrade"}, "[NAME...]", "Refresh, upgrade and clean up everything", 0, cmdUp},
		{[]string{"info", "show"}, "NAME...", "Show details from every source", 1, cmdInfo},
		{[]string{"ls", "list"}, "[TEXT]", "List what you installed (-a adds dependencies, --size sorts by size)", 0, cmdList},
		{[]string{"out", "outdated"}, "", "List available upgrades without changing anything", 0, none(cmdOutdated)},
		{[]string{"check"}, "", "Refresh the lists, then show upgrades. Never needs a password", 0, none(cmdCheck)},
		{[]string{"re", "reinstall"}, "NAME...", "Reinstall packages", 1, cmdReinstall},
		{[]string{"hold", "pin"}, "NAME...", "Keep packages at their current version", 1, func(a []string) error { return cmdHold(a, true) }},
		{[]string{"unhold", "unpin"}, "NAME...", "Let held packages upgrade again", 1, func(a []string) error { return cmdHold(a, false) }},
		{[]string{"deps"}, "NAME...", "Show the dependency tree", 1, cmdDeps},
		{[]string{"why"}, "NAME...", "Show why a package is installed", 1, cmdWhy},
		{[]string{"files"}, "NAME...", "List the files a package installed", 1, cmdFiles},
		{[]string{"own"}, "FILE|COMMAND", "Find the package behind a file or command", 1, cmdOwn},
		{[]string{"clean"}, "", "Clear caches, old versions and unused dependencies", 0, func([]string) error { return cmdClean(false) }},
		{[]string{"auto", "autoremove"}, "", "Remove only the unused dependencies", 0, func([]string) error { return cmdClean(true) }},
		{[]string{"audit"}, "", "Check installed formulae for known vulnerabilities", 0, none(cmdAudit)},
		{[]string{"news"}, "", "Read Homebrew and MacPorts announcements", 0, none(cmdNews)},
		{[]string{"hist", "history"}, "", "Show what pint has changed", 0, none(cmdHistory)},
		{[]string{"src", "sources"}, "", "Show sources and whether they are trusted", 0, none(cmdSources)},
		{[]string{"doctor"}, "", "Run each source's own health check", 0, none(cmdDoctor)},
		{[]string{"completion"}, "SHELL", "Print completions for fish, zsh or bash", 1, cmdCompletion},
		{[]string{"help"}, "", "Show this help", 0, none(func() error { usage(); return nil })},
	}
}

func usage() {
	fmt.Printf("%s %s, one front end for Homebrew and MacPorts\n\n", bold("pint"), version)
	fmt.Printf(" %s %s\n", pad(bold("pint NAME"), 27), "Search, then pick by number to install")
	for _, c := range commands {
		fmt.Printf(" %s %s\n", pad(bold("pint "+c.names[0])+" "+dim(c.args), 27), c.help)
	}
	fmt.Printf("\n%s\n", bold("Options"))
	for _, o := range [][2]string{
		{"--brew --cask --port", "Only use these sources. Also works in names: pint in port/NAME"},
		{"-y, --yes", "Answer yes to the final question"},
		{"-n, --dry-run", "Show the plan and stop"},
		{"-a, --all", "Show everything instead of a short list"},
		{"-l, --limit N", "How many results pint se shows (25)"},
		{"--force", "rm: remove even when something depends on it"},
		{"--purge", "rm: also delete an app's settings and data"},
		{"--greedy", "up: include apps that update themselves"},
		{"--no-clean", "up: skip the clean-up"},
		{"--json", "out, check: machine-readable output"},
		{"-v, --verbose", "Show raw output from brew and port"},
		{"--no-color", "Plain text (NO_COLOR works too)"},
	} {
		fmt.Printf(" %s %s\n", pad(o[0], 27), o[1])
	}
	fmt.Printf("\n%s\n", dim("To search for a package named like a command, use pint -- NAME"))
}

func parseArgs(argv []string) (cmd *command, args []string, err error) {
	literal := false
	for n := 0; n < len(argv); n++ {
		a := argv[n]
		if literal || a == "-" || !strings.HasPrefix(a, "-") {
			if cmd == nil && len(args) == 0 && !literal {
				if cmd = lookup(a); cmd != nil {
					continue
				}
			}
			args = append(args, a)
			continue
		}
		switch a {
		case "--":
			literal = true
		case "-y", "--yes":
			opt.yes = true
		case "-n", "--dry-run":
			opt.dry = true
		case "-a", "--all":
			opt.all = true
		case "-v", "--verbose":
			opt.verbose = true
		case "--force":
			opt.force = true
		case "--purge":
			opt.purge = true
		case "--greedy":
			opt.greedy = true
		case "--no-clean":
			opt.noClean = true
		case "--size":
			opt.size = true
		case "--unattended": // PintPour: like --yes, and only asks for a password if ports need it
			opt.yes, opt.unattended = true, true
		case "--json":
			opt.json = true
		case "--no-color":
			useColor = false
		case "--brew":
			opt.kinds[Brew] = true
		case "--cask":
			opt.kinds[Cask] = true
		case "--port":
			opt.kinds[Port] = true
		case "-h", "--help":
			cmd = lookup("help")
			return cmd, nil, nil
		case "-V", "--version":
			return &command{run: func([]string) error { fmt.Println("pint " + version); return nil }}, nil, nil
		case "-l", "--limit":
			n++
			if n < len(argv) {
				opt.limit, err = strconv.Atoi(argv[n])
			}
			if n >= len(argv) || err != nil || opt.limit < 1 {
				return nil, nil, fmt.Errorf("%s needs a number", a)
			}
		default:
			return nil, nil, fmt.Errorf("unknown option %s, see pint help", a)
		}
	}
	return
}

func lookup(s string) *command {
	for i := range commands {
		for _, n := range commands[i].names {
			if n == s {
				return &commands[i]
			}
		}
	}
	return nil
}

func main() {
	useColor = outTTY && os.Getenv("NO_COLOR") == "" && os.Getenv("TERM") != "dumb" || os.Getenv("CLICOLOR_FORCE") == "1"
	if len(os.Args) == 3 && os.Args[1] == "__names" {
		_ = cmdNames(os.Args[2])
		return
	}
	cmd, args, err := parseArgs(os.Args[1:])
	if err == nil && os.Geteuid() == 0 {
		err = errors.New("run pint as yourself, not with sudo; it asks for your password when it needs it")
	}
	if err == nil {
		switch {
		case cmd == nil && len(args) == 0:
			usage()
		case cmd == nil:
			err = cmdPick(args)
		case len(args) < cmd.min:
			err = fmt.Errorf("usage: pint %s %s", cmd.names[0], cmd.args)
		default:
			err = cmd.run(args)
		}
	}
	switch {
	case err == nil:
	case errors.Is(err, errCancel):
		if !opt.dry {
			fmt.Println(dim(" Cancelled, stopping here"))
			os.Exit(130)
		}
	case errors.Is(err, errQuiet):
		os.Exit(1)
	default:
		fail("%v", err)
		os.Exit(1)
	}
}

func cmdCompletion(args []string) error {
	var words, installed, available []string
	for _, c := range commands {
		words = append(words, c.names[0])
		switch c.names[0] {
		case "rm", "up", "re", "hold", "unhold", "why", "files":
			installed = append(installed, c.names[0])
		case "in", "info", "deps", "se":
			available = append(available, c.names[0])
		}
	}
	switch args[0] {
	case "fish":
		fmt.Println("complete -c pint -f")
		for _, c := range commands {
			fmt.Printf("complete -c pint -n __fish_use_subcommand -a %s -d %q\n", c.names[0], c.help)
		}
		fmt.Printf("complete -c pint -n '__fish_seen_subcommand_from %s' -a '(pint __names installed)'\n", strings.Join(installed, " "))
		fmt.Printf("complete -c pint -n '__fish_seen_subcommand_from %s' -a '(pint __names all)'\n", strings.Join(available, " "))
	case "zsh":
		fmt.Printf("#compdef pint\n_pint() {\n  if (( CURRENT == 2 )); then compadd %s; return; fi\n  case $words[2] in\n    %s) compadd -- ${(f)\"$(pint __names installed)\"} ;;\n    %s) compadd -- ${(f)\"$(pint __names all)\"} ;;\n  esac\n}\ncompdef _pint pint\n",
			strings.Join(words, " "), strings.Join(installed, "|"), strings.Join(available, "|"))
	case "bash":
		fmt.Printf("_pint() {\n  local cur=${COMP_WORDS[COMP_CWORD]} list\n  if (( COMP_CWORD == 1 )); then list='%s'\n  else case ${COMP_WORDS[1]} in\n    %s) list=$(pint __names installed) ;;\n    %s) list=$(pint __names all) ;;\n  esac; fi\n  COMPREPLY=( $(compgen -W \"$list\" -- \"$cur\") )\n}\ncomplete -F _pint pint\n",
			strings.Join(words, " "), strings.Join(installed, "|"), strings.Join(available, "|"))
	default:
		return fmt.Errorf("completions exist for fish, zsh and bash")
	}
	return nil
}
