// Package cli handles the interactive and scripted goairix commands.
package cli

import (
	"bufio"
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"maps"
	"path/filepath"
	"slices"
	"strings"

	"github.com/goairix/cli/internal/scaffold"
	"golang.org/x/mod/modfile"
)

const moduleUsage = "goairix module add <name> [--dry-run]"

const usage = "goairix new <name> --go-module <path> --components <list> [--dry-run]\ngoairix add <component...> [--dry-run]\n" + moduleUsage + "\n" + stackUsage + "\ngoairix version"

// Run executes one command in root. Interactive prompts share flag validation.
func Run(ctx context.Context, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "help", "-h", "--help":
		if _, err := fmt.Fprintln(out, usage); err != nil {
			return err
		}
		return nil
	case "stack":
		return stackCommand(ctx, root, args[1:], in, out, tty)
	case "version":
		if len(args) != 1 {
			return errors.New("usage: goairix version")
		}
		p, err := scaffold.EmbeddedPack()
		if err != nil {
			return err
		}
		if _, err := fmt.Fprintf(out, "goairix %s\ntemplates %s sha256=%s\napp %s\n", scaffold.Version, p.Lock.Version, p.Lock.SHA256, p.Lock.AppCommit); err != nil {
			return err
		}
		return nil
	case "new":
		return create(ctx, root, args[1:], in, out, tty)
	case "module":
		return addModule(ctx, root, args[1:], out)
	case "add":
		return add(ctx, root, args[1:], out)
	default:
		return fmt.Errorf("unknown command %q\n%s", args[0], usage)
	}
}

func create(ctx context.Context, root string, args []string, in io.Reader, out io.Writer, tty bool) error {
	if len(args) == 0 || strings.HasPrefix(args[0], "-") {
		return errors.New("usage: " + strings.Split(usage, "\n")[0])
	}
	flags := flag.NewFlagSet("new", flag.ContinueOnError)
	flags.SetOutput(out)
	module := flags.String("go-module", "", "Go module path")
	choices := flags.String("components", "", "comma-separated component names")
	dry := flags.Bool("dry-run", false, "preview project")
	if err := flags.Parse(args[1:]); err != nil {
		return err
	}
	if flags.NArg() != 0 {
		return fmt.Errorf("unexpected arguments: %v", flags.Args())
	}
	pack, err := scaffold.EmbeddedPack()
	if err != nil {
		return err
	}
	reader := bufio.NewReader(in)
	var missing []string
	prompt := func(value *string, key, question, fallback string) error {
		if *value != "" {
			return nil
		}
		if !tty {
			missing = append(missing, key)
			return nil
		}
		if _, err := fmt.Fprint(out, question); err != nil {
			return err
		}
		line, e := reader.ReadString('\n')
		if e != nil && len(line) == 0 {
			return e
		}
		*value = strings.TrimSpace(line)
		if *value == "" {
			*value = fallback
		}
		return nil
	}
	if err = prompt(module, "--go-module", "Go module: ", ""); err != nil {
		return err
	}
	available := strings.Join(slices.Sorted(maps.Keys(pack.Catalog.Components)), ", ")
	if err = prompt(choices, "--components", "Components ("+available+") [http]: ", "http"); err != nil {
		return err
	}
	if len(missing) > 0 {
		return fmt.Errorf("non-interactive creation requires %s", strings.Join(missing, " and "))
	}
	requested := strings.Split(*choices, ",")
	for i := range requested {
		requested[i] = strings.TrimSpace(requested[i])
	}
	project, err := scaffold.NewProject(pack, args[0], *module, requested)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Project: %s\nModule: %s\nComponents: %s\n", filepath.Join(root, project.Name), project.Module, strings.Join(project.Components, ", ")); err != nil {
		return err
	}
	if *dry {
		files, e := pack.Render(project)
		if e != nil {
			return e
		}
		dependencies, err := modfile.Parse("go.mod", files["go.mod"].Data, nil)
		if err != nil {
			return err
		}
		for _, dep := range dependencies.Require {
			if _, err := fmt.Fprintf(out, "require %s %s\n", dep.Mod.Path, dep.Mod.Version); err != nil {
				return err
			}
		}
		paths := slices.Collect(maps.Keys(files))
		outputs, err := scaffold.GeneratedPaths(files)
		if err != nil {
			return err
		}
		paths = append(paths, outputs...)
		slices.Sort(paths)
		for _, p := range paths {
			if _, err := fmt.Fprintln(out, p); err != nil {
				return err
			}
		}
		return nil
	}
	return scaffold.Create(ctx, root, project)
}

func add(ctx context.Context, root string, args []string, out io.Writer) error {
	dry := false
	var requested []string
	for _, v := range args {
		switch {
		case v == "--dry-run":
			dry = true
		case strings.HasPrefix(v, "-"):
			return fmt.Errorf("unknown option %s", v)
		default:
			requested = append(requested, v)
		}
	}
	if len(requested) == 0 {
		return errors.New("goairix add requires at least one component")
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	changes, err := scaffold.PlanAdd(ctx, root, requested)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(out, "Requested: %s\nAdded: %s\n", strings.Join(changes.Requested, ", "), strings.Join(changes.Added, ", ")); err != nil {
		return err
	}
	for _, p := range changes.Paths() {
		if _, err := fmt.Fprintln(out, p); err != nil {
			return err
		}
	}
	for _, p := range changes.Regenerated {
		if _, err := fmt.Fprintln(out, "possibly regenerated", p); err != nil {
			return err
		}
	}
	for _, p := range changes.PossiblyRemoved {
		if _, err := fmt.Fprintln(out, "possibly removed", p); err != nil {
			return err
		}
	}
	for _, k := range changes.ConfigKeys {
		if _, err := fmt.Fprintln(out, "config", k); err != nil {
			return err
		}
	}
	for _, n := range changes.Notes {
		if _, err := fmt.Fprintln(out, n); err != nil {
			return err
		}
	}
	if len(changes.Paths()) == 0 {
		if _, err := fmt.Fprintln(out, "All requested components are already installed."); err != nil {
			return err
		}
		return nil
	}
	if dry {
		return nil
	}
	return scaffold.ApplyAdd(ctx, root, changes)
}

func addModule(ctx context.Context, root string, args []string, out io.Writer) error {
	dry := len(args) == 3 && args[2] == "--dry-run"
	if (len(args) != 2 && !dry) || args[0] != "add" {
		return errors.New("usage: " + moduleUsage)
	}
	if !dry {
		if err := scaffold.RecoverAdd(ctx, root); err != nil {
			return err
		}
	}
	changes, err := scaffold.PlanModule(ctx, root, args[1])
	if err != nil {
		return err
	}
	for _, name := range changes.Paths() {
		if _, err := fmt.Fprintln(out, name); err != nil {
			return err
		}
	}
	if dry {
		return nil
	}
	return scaffold.ApplyAdd(ctx, root, changes)
}
