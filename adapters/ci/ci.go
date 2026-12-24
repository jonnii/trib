// Package ci reads what a project's CI runs, for trib init.
package ci

import "github.com/jonnii/trib/internal/setup"

// Sources has every CI that trib init can read.
var Sources = []setup.Source{gitHubActions}
