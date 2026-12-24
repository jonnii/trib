package host

const SettingsFile = settingsFile

func (h *Host) Within() string { return h.within }

func (h *Host) Clone(name string) string { return h.clone(name) }

func (p Project) Validate() error { return p.validate() }

// At gives where the page of a project listens, and what is wrong.
func (h *Host) At(name string) (page, problem string) {
	page, _, problem = h.runner(name).at()
	return page, problem
}
