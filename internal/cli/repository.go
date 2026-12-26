package cli

import (
	"flag"
	"os"
	"runtime"

	"github.com/jonnii/trib/internal/engine"
)

type repositoryOptions struct {
	ref   string
	local bool
}

// Commands that require the remote accept -ref alone.
func targetFlags(flags *flag.FlagSet) *repositoryOptions {
	r := &repositoryOptions{}
	flags.StringVar(&r.ref, "ref", "main", "")
	return r
}

func repositoryFlags(flags *flag.FlagSet) *repositoryOptions {
	r := targetFlags(flags)
	flags.BoolVar(&r.local, "local", false, "")
	return r
}

func (r *repositoryOptions) open() (*engine.Trib, error) {
	return engine.Open(".", os.Stdout, engine.Options{Jobs: runtime.NumCPU(), Local: r.local})
}

func (r *repositoryOptions) reader() (*engine.Reader, error) {
	return engine.OpenReader(".", r.local)
}
