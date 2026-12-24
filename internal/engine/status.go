package engine

// SkippedWarning describes settings that the watcher did not recognize.
func (s *Snapshot) SkippedWarning() string {
	if len(s.Skipped) == 0 {
		return ""
	}
	return saySkipped("trib watch", s.Skipped)
}
