package github

import "testing"

func TestHost(t *testing.T) {
	for set, want := range map[string]Site{
		"":                   {"github.com", "https://github.com", "https://api.github.com"},
		"GitHub.example.com": {"github.example.com", "https://github.example.com", "https://github.example.com/api/v3"},
		"octo.ghe.com":       {"octo.ghe.com", "https://octo.ghe.com", "https://api.octo.ghe.com"},
	} {
		t.Setenv(HostVariable, set)
		if got, err := Host(); err != nil || got != want {
			t.Errorf("%q: %+v, %v", set, got, err)
		}
	}
	for _, bad := range []string{"https://github.example.com", "github.example.com/", "a@b", "github.example.com:8443", " "} {
		t.Setenv(HostVariable, bad)
		if got, err := Host(); err == nil {
			t.Errorf("%q: %+v", bad, got)
		}
	}
}
