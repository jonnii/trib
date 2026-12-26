package github

import (
	"cmp"
	"fmt"
	"os"
	"regexp"
	"strings"

	"github.com/jonnii/trib/adapter"
)

const (
	// HostVariable names the GitHub that a team uses, if that isn't github.com.
	HostVariable = adapter.PrivatePrefix + "GITHUB_HOST"
	// Com is the GitHub that everybody shares.
	Com = "github.com"
)

// Site is one GitHub: github.com, a company's own part of ghe.com, or a server of its own.
type Site struct {
	Host string
	Web  string // the address of its pages
	API  string // and of its REST API
}

var hostName = regexp.MustCompile(`^[a-z0-9]([a-z0-9.-]*[a-z0-9])?$`)

// Host is the site that HostVariable names, or github.com.
func Host() (Site, error) {
	host := strings.ToLower(cmp.Or(os.Getenv(HostVariable), Com))
	if !hostName.MatchString(host) {
		return Site{}, fmt.Errorf("%s has to be only a host, such as github.example.com, and not %q", HostVariable, host)
	}
	return At(host), nil
}

// At is the site of a host. See https://docs.github.com/en/enterprise-server/rest/using-the-rest-api/getting-started-with-the-rest-api.
func At(host string) Site {
	host = strings.ToLower(host)
	if host == "ssh."+Com { // for git over the port of https
		host = Com
	}
	s := Site{Host: host, Web: "https://" + host, API: "https://" + host + "/api/v3"}
	if host == Com || strings.HasSuffix(host, ".ghe.com") {
		s.API = "https://api." + host
	}
	return s
}
