package cli

import (
	"context"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/engine"
	"github.com/jonnii/trib/internal/host"
)

// projectsVariable has projects to begin with, as name=address, with spaces between them.
const projectsVariable = "TRIB_PROJECTS"

func hostCommand(ctx context.Context, flags *flag.FlagSet, args []string) error {
	var dir, addr, connect string
	flags.StringVar(&dir, "dir", "trib-host", "")
	flags.StringVar(&connect, "connect", "", "")
	flags.StringVar(&addr, "addr", "127.0.0.1:7337", "")
	if err := parse(flags, args); err != nil {
		return err
	}
	program, err := os.Executable()
	if err != nil {
		return err
	}
	connector := ""
	if connect != "" {
		if !config.ValidName(connect) {
			return fmt.Errorf("-connect needs the name of an adapter, not %q", connect)
		}
		if connector, err = exec.LookPath("trib-connect-" + connect); err != nil {
			return fmt.Errorf("-connect %s: %w", connect, err)
		}
		if connector, err = filepath.Abs(connector); err != nil {
			return err
		}
	}
	h, err := host.Open(host.Options{Connector: connector, Dir: dir, Password: os.Getenv(engine.PasswordVariable), Out: os.Stdout, Program: program})
	if err != nil {
		return err
	}
	known := map[string]bool{}
	for _, p := range h.Projects() {
		known[p.Name] = true
	}
	for _, word := range strings.Fields(os.Getenv(projectsVariable)) {
		name, url, ok := strings.Cut(word, "=")
		if !ok {
			return fmt.Errorf("%s needs name=address for each project, not %q", projectsVariable, word)
		}
		if known[name] {
			continue // what was decided on the page counts
		}
		if err := h.Put(host.Project{Name: name, URL: url}); err != nil {
			return fmt.Errorf("%s: %w", projectsVariable, err)
		}
	}
	return h.Serve(ctx, addr)
}
