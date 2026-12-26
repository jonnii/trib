package adapter

import (
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// Which tools a team uses is only known to the adapters. trib itself can't depend on one.
func TestTheCoreNamesNoTool(t *testing.T) {
	tools := regexp.MustCompile(`(?i)stackit|github|gitlab|railway|octopus|mergiraf|refs/pull/`)
	allowed := []string{
		"github.com/jonnii/trib",          // where trib is
		"github.com/BurntSushi/toml",      // a library, by where it is
		"github.com/charmbracelet/x/ansi", // terminal text, also a library
		"trib adapter check forge github", // an example of a command
		"trib-forge-github",               // what that runs
		`"x-github-event": "push"`,        // what any adapter is tried with
	}
	seen := 0
	for _, dir := range []string{"../internal", "../apps"} {
		err := filepath.WalkDir(dir, func(path string, d fs.DirEntry, err error) error {
			if err != nil || d.IsDir() || strings.HasSuffix(path, "_test.go") || strings.HasSuffix(path, ".test.mjs") {
				return err
			}
			switch filepath.Ext(path) {
			case ".go", ".js", ".html":
			default:
				return nil
			}
			seen++
			data, err := os.ReadFile(path)
			if err != nil {
				return err
			}
			number := 0
			for line := range strings.Lines(string(data)) {
				number++
				text := line
				for _, ok := range allowed {
					text = strings.ReplaceAll(text, ok, "")
				}
				if comment := strings.TrimSpace(text); strings.HasPrefix(comment, "//") {
					continue
				}
				if tool := tools.FindString(text); tool != "" {
					t.Errorf("%s:%d names %s, which belongs in an adapter: %s", path, number, tool, strings.TrimSpace(line))
				}
			}
			return nil
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	if seen < 20 {
		t.Errorf("only looked at %d files", seen)
	}
}
