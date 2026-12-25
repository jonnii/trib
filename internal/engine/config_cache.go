package engine

import (
	"maps"
	"slices"
	"sync"

	cfg "github.com/jonnii/trib/internal/config"
)

// parsedConfigs remembers what the last trib.yaml files say. A watcher reads the same one
// several times a round, and reading YAML takes far longer than looking it up.
var parsedConfigs configCache

// mostConfigs is how many it remembers. There are more than one while a change to the file is
// on its way through the stages.
const mostConfigs = 16

type configCache struct {
	mu   sync.Mutex
	last []parsedConfig // the one used last comes last
}

type parsedConfig struct {
	data   string
	config *Config
}

func (c *configCache) parse(data string) (*Config, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if i := slices.IndexFunc(c.last, func(p parsedConfig) bool { return p.data == data }); i >= 0 {
		found := c.last[i]
		c.last = append(slices.Delete(c.last, i, i+1), found)
		return ownConfig(found.config), nil
	}
	config, err := cfg.Parse([]byte(data))
	if err != nil {
		return nil, err
	}
	if len(c.last) == mostConfigs {
		c.last = slices.Delete(c.last, 0, 1)
	}
	c.last = append(c.last, parsedConfig{data, config})
	return ownConfig(config), nil
}

// ownConfig is a copy whose checks and stages can be changed or added to. What is in those is
// shared, and nobody changes it.
func ownConfig(c *Config) *Config {
	own := *c
	own.Checks, own.Stages = maps.Clone(c.Checks), slices.Clone(c.Stages)
	for i := range own.Stages {
		s := &own.Stages[i]
		s.Checks, s.Uses = slices.Clone(s.Checks), slices.Clone(s.Uses)
	}
	return &own
}
