// Package setup drafts what a project needs to start using trib, from what it already has.
package setup

import (
	"bytes"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/skills"
	"go.yaml.in/yaml/v3"
)

// Check is a command that trib.yaml could have.
type Check struct {
	Name, Run string
	From      string // where it comes from
	Mise      []string
}

type skipped struct{ run, from, why string }

// Draft is what a project's files say about how to check it.
type Draft struct {
	Checks  []Check
	skipped []skipped
}

// Source adds the checks that a tool runs for a project. It adds none if the project doesn't
// use that tool.
type Source func(files fs.FS, d *Draft) error

// Skip notes a command that looks like a check but can't be one as it is.
func (d *Draft) Skip(run, from, why string) {
	d.skipped = append(d.skipped, skipped{run, from, why})
}

// Add puts a check in the draft, unless it is there already, and gives it a name of its own.
func (d *Draft) Add(c Check) {
	name := c.Name
	for i, n := 0, 2; i < len(d.Checks); i++ {
		if d.Checks[i].Run == c.Run {
			return
		}
		if d.Checks[i].Name == c.Name {
			c.Name = fmt.Sprintf("%s-%d", name, n)
			i, n = -1, n+1
		}
	}
	d.Checks = append(d.Checks, c)
}

// skillFiles is where coding agents look for skills: Claude Code in the first, and Codex,
// Gemini CLI and Copilot in the second.
var skillFiles = []string{".claude/skills/trib/SKILL.md", ".agents/skills/trib/SKILL.md"}

// ErrNothing means that there was nothing to draft checks from.
var ErrNothing = errors.New("found no checks to start from")

// Init writes a trib.yaml and the skill for coding agents into a repository. It changes no file
// that is there, and commits nothing. What the sources find is what the project has to pass
// today, so it goes by the project's tools only if they find nothing.
func Init(root string, out io.Writer, sources ...Source) error {
	top, err := os.OpenRoot(root)
	if err != nil {
		return err
	}
	defer top.Close()
	var wrote []string
	var d Draft
	if _, err := top.Lstat(config.File); err == nil {
		fmt.Fprintf(out, "%s is there already, so it stays as it is\n", config.File)
	} else if !errors.Is(err, fs.ErrNotExist) {
		return err
	} else {
		for _, source := range sources {
			if err := source(top.FS(), &d); err != nil {
				return err
			}
		}
		if len(d.Checks) == 0 {
			d.tools(top.FS())
		}
		if len(d.Checks) == 0 {
			d.explain(out)
			return fmt.Errorf("%w: write a %s yourself, such as\n\n%s", ErrNothing, config.File, example)
		}
		data, err := d.file()
		if err != nil {
			return err
		}
		if err := create(top, config.File, data); err != nil {
			return err
		}
		fmt.Fprintf(out, "wrote %s with %s:\n", config.File, count(len(d.Checks), "check"))
		for _, c := range d.Checks {
			fmt.Fprintf(out, "  %s\n      %s\n", c.Name, FirstLine(c.Run))
		}
		wrote = append(wrote, config.File)
	}
	for _, name := range skillFiles {
		switch have, err := top.ReadFile(name); {
		case err == nil && string(have) != skills.Trib:
			fmt.Fprintf(out, "%s differs from this version of trib's, so it stays as it is; trib skill prints this one\n", name)
		case err == nil:
		case !errors.Is(err, fs.ErrNotExist):
			return err
		default:
			if err := create(top, name, []byte(skills.Trib)); err != nil {
				return err
			}
			fmt.Fprintf(out, "wrote %s, which tells coding agents how to use trib\n", name)
			wrote = append(wrote, name)
		}
	}
	d.explain(out)
	if len(wrote) == 0 {
		fmt.Fprintln(out, "\nnothing to do")
		return nil
	}
	fmt.Fprintf(out, `
Next:
  1. Read %s. Each check runs in a checkout of its own, without files that git
     ignores, so it has to install and build what it needs itself.
`, config.File)
	if slices.ContainsFunc(d.Checks, func(c Check) bool { return len(c.Mise) > 0 }) {
		fmt.Fprintln(out, "     Install mise locally and on workers. Each mise check trusts its own checkout.")
		files := func(name string) string {
			data, _ := top.ReadFile(name)
			return string(data)
		}
		if warning := config.LooseTools(files); warning != "" {
			fmt.Fprintln(out, "     "+warning)
		}
	}
	if slices.ContainsFunc(d.Checks, func(c Check) bool { return len(c.Mise) == 0 && strings.Contains(c.Run, "mise ") }) {
		fmt.Fprint(out, `     mise only runs in folders that it trusts, and trib's are in your cache. Allow them with
       mise settings add trusted_config_paths ~/.cache/trib    (macOS: ~/Library/Caches/trib)
`)
	}
	fmt.Fprintf(out, `  2. Try the checks, and commit if they pass:
       git add %s
       trib commit -m "Check changes with trib"
  3. Once that is on your main branch, trib watch keeps checking it.
`, strings.Join(wrote, " "))
	return nil
}

const example = `checks:
  test: ./run-tests

stages:
  - name: fast
    checks: [test]
`

// create writes a new file, and the folders for it.
func create(top *os.Root, name string, data []byte) error {
	if err := top.MkdirAll(filepath.Dir(name), 0o755); err != nil {
		return err
	}
	f, err := top.OpenFile(name, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o644)
	if err != nil {
		return err
	}
	_, err = f.Write(data)
	return errors.Join(err, f.Close())
}

// explain says which commands aren't in the draft, and why.
func (d *Draft) explain(out io.Writer) {
	if len(d.skipped) == 0 {
		return
	}
	fmt.Fprintf(out, "\nleft out %s that you may want to add yourself:\n", count(len(d.skipped), "command"))
	for _, s := range d.skipped {
		fmt.Fprintf(out, "  %s\n      %s, from %s\n", FirstLine(s.run), s.why, s.from)
	}
}

// file is the draft as a trib.yaml.
func (d *Draft) file() ([]byte, error) {
	text := func(s string) *yaml.Node {
		n := &yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: s}
		if strings.Contains(s, "\n") {
			n.Style = yaml.LiteralStyle
		}
		return n
	}
	checks := &yaml.Node{Kind: yaml.MappingNode}
	names := &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
	from := ""
	for _, c := range d.Checks {
		key := text(c.Name)
		if c.From != from {
			key.HeadComment = "From " + c.From + "."
			from = c.From
		}
		value := text(c.Run)
		if len(c.Mise) > 0 {
			tasks := text(c.Mise[0])
			if len(c.Mise) > 1 {
				tasks = &yaml.Node{Kind: yaml.SequenceNode, Style: yaml.FlowStyle}
				for _, task := range c.Mise {
					tasks.Content = append(tasks.Content, text(task))
				}
			}
			value = &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{text("mise"), tasks}}
		}
		checks.Content = append(checks.Content, key, value)
		names.Content = append(names.Content, text(c.Name))
	}
	stage := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{text("name"), text("fast"), text("checks"), names}}
	stages := text("stages")
	stages.HeadComment = "Work has to pass the first stage to land. Later stages can have slower checks."
	root := &yaml.Node{Kind: yaml.MappingNode, Content: []*yaml.Node{
		text("checks"), checks,
		stages, {Kind: yaml.SequenceNode, Content: []*yaml.Node{stage}},
	}}
	var b bytes.Buffer
	b.WriteString("# Drafted by trib init. Each check runs in a checkout of its own.\n")
	enc := yaml.NewEncoder(&b)
	enc.SetIndent(2)
	if err := errors.Join(enc.Encode(root), enc.Close()); err != nil {
		return nil, err
	}
	if _, err := config.Parse(b.Bytes()); err != nil {
		return nil, fmt.Errorf("drafted a file that trib can't read: %w", err)
	}
	return b.Bytes(), nil
}

func count(n int, what string) string {
	if n != 1 {
		what += "s"
	}
	return fmt.Sprintf("%d %s", n, what)
}

// FirstLine is enough of a command to recognize it by.
func FirstLine(s string) string {
	line, more, _ := strings.Cut(strings.TrimPrefix(strings.TrimSpace(s), "set -e\n"), "\n")
	if more != "" {
		line += " ..."
	}
	return line
}
