package config

import (
	"strings"
	"testing"
)

func TestLooseTools(t *testing.T) {
	const lock = "[[tools.node]]\nversion = \"26.1.0\"\n"
	for _, c := range []struct{ file, text, lock, loose string }{
		{"mise.toml", `tools.node = "latest"`, "", "node latest"},
		{"mise.toml", "[tools]\nnode = '26'\ngo = '1.27.5'\npython = '3.13'", "", "node 26, python 3.13"},
		{"mise.toml", "[tools]\nnode = '26'\npython = '3.13'", lock, "python 3.13"},
		{"mise.toml", "[tools]\nnode = '26'", lock, ""},
		{"mise.toml", "[tools]\nnode = '26'", lock + "specifiers = ['26']", ""},
		{"mise.toml", "[tools]\nnode = '26'", lock + "specifiers = ['24']", "node 26"},
		{"mise.toml", "[tools]\nnode = ['26.1.0', 'lts']", "", "node lts"},
		{"mise.toml", "[tools.node]\nversion = 'prefix:26'\npostinstall = 'x'", "", "node prefix:26"},
		{"mise.toml", "[[tools.node]]\nversion = '26'", "", "node 26"},
		{"mise.toml", "[tools]\n'cargo:eza' = { version = 'latest' }", "", "cargo:eza latest"},
		{"mise.toml", "[tools]\njq = '1.8'\nnode = 'path:/opt/node'\nx = 'tag:v1'\ny = 'ref:main'", "", "y ref:main"},
		{".config/mise/config.toml", "[tools]\nnode = '26'", lock, ""},
		{".config/mise/config.toml", "[tools]\nnode = '26'", "", "node 26"},
		{"mise.toml", "[tasks]\ntest = 'true'", "", ""},
		{"mise.toml", "[tools", "", ""},
		{"other.toml", "[tools]\nnode = '26'", "", ""},
	} {
		dir := c.file[:strings.LastIndex(c.file, "/")+1]
		got := LooseTools(func(name string) string {
			return map[string]string{c.file: c.text, dir + "mise.lock": c.lock}[name]
		})
		if c.loose == "" && got != "" || !strings.Contains(got, " of "+c.loose+" on each") && c.loose != "" {
			t.Errorf("%s %q: %q, want %q", c.file, c.text, got, c.loose)
		}
	}
}
