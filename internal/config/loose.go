package config

import (
	"fmt"
	"maps"
	"path"
	"regexp"
	"slices"
	"strings"

	"github.com/BurntSushi/toml"
)

// miseConfigs are the files at the top of a project that can name its tools for everyone.
// The ones for a mise environment or one machine aren't here, since they don't always count.
var miseConfigs = []string{
	"mise.toml", ".mise.toml", ".config/mise.toml",
	"mise/config.toml", ".mise/config.toml", ".config/mise/config.toml", ".config/mise/mise.toml",
}

// ToolFiles lists the distinct files LooseTools may read from one tree.
func ToolFiles() []string {
	files := slices.Clone(miseConfigs)
	for _, name := range miseConfigs {
		lock := path.Join(path.Dir(name), "mise.lock")
		if !slices.Contains(files, lock) {
			files = append(files, lock)
		}
	}
	return files
}

// LooseTools warns if machines may run different versions of the tools in a project's mise
// configuration, or returns nothing. files reads a file of the project, and returns nothing
// if it isn't there.
func LooseTools(files func(name string) string) string {
	var loose []string
	for _, name := range miseConfigs {
		var config struct {
			Tools map[string]any `toml:"tools"`
		}
		var lock miseLock
		// mise itself says what is wrong with a file that can't be read.
		if _, err := toml.Decode(files(name), &config); err != nil {
			continue
		}
		toml.Decode(files(path.Join(path.Dir(name), "mise.lock")), &lock)
		for _, tool := range slices.Sorted(maps.Keys(config.Tools)) {
			for _, version := range versions(config.Tools[tool]) {
				if isLoose(tool, version) && !lock.has(tool, version) {
					loose = append(loose, fmt.Sprintf("%s %s", tool, version))
				}
			}
		}
	}
	if len(loose) == 0 {
		return ""
	}
	return fmt.Sprintf("mise can pick a different version of %s on each machine, or tomorrow, and evidence doesn't tell them apart; run mise lock and commit mise.lock",
		strings.Join(slices.Compact(loose), ", "))
}

type miseLock struct {
	Tools map[string][]struct {
		Specifiers []string `toml:"specifiers"` // the versions asked for that it answers
	} `toml:"tools"`
}

// has says whether mise takes that version of a tool from the lockfile. It ignores entries
// for other requests, so a lockfile from before the request changed doesn't count. Old
// lockfiles don't say which they are for.
func (l miseLock) has(tool, version string) bool {
	for _, entry := range l.Tools[tool] {
		if len(entry.Specifiers) == 0 || slices.Contains(entry.Specifiers, version) {
			return true
		}
	}
	return false
}

// versions are those that an entry of [tools] asks for: a version, a table with one, or a
// list of either.
func versions(entry any) (found []string) {
	switch entry := entry.(type) {
	case string:
		return []string{entry}
	case map[string]any:
		return versions(entry["version"])
	case []map[string]any:
		for _, e := range entry {
			found = append(found, versions(e)...)
		}
	case []any:
		for _, e := range entry {
			found = append(found, versions(e)...)
		}
	}
	return found
}

// threeParts are tools whose versions always have three parts, so that two are loose. For
// others, such as jq 1.8, there is no telling.
var threeParts = []string{"node", "python", "go", "ruby", "rust", "bun", "deno", "zig", "terraform", "pnpm", "npm", "uv"}

var (
	numbered = regexp.MustCompile(`^v?\d`)
	commit   = regexp.MustCompile(`^(ref|rev):[0-9a-f]{40}$`)
)

func isLoose(tool, version string) bool {
	switch kind, _, _ := strings.Cut(version, ":"); {
	case version == "" || strings.Contains(version, "{{"):
		return false // mise reads the rest from elsewhere
	case kind == "path" || version == "system":
		return false // locking doesn't help
	case kind == "tag" || commit.MatchString(version):
		return false
	case kind != version: // prefix:, sub-1:, ref: with a branch
		return true
	case strings.ContainsAny(version, "*^~<> "):
		return true
	case !strings.Contains(version, "."):
		return true
	}
	return slices.Contains(threeParts, tool) && numbered.MatchString(version) && strings.Count(version, ".") < 2
}
