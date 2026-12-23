package main

import _ "embed"

// skill tells an agent when to use which command. It is part of trib so that the two
// match. Everything it says is about commands that people use too.
//
//go:embed skills/trib/SKILL.md
var skill string
