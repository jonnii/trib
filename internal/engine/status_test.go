package engine

func (f *fixture) writeQueue() {
	f.t.Helper()
	s, err := f.Snapshot(f.t.Context(), "main")
	if err != nil {
		f.t.Fatal(err)
	}
	s.Queue.WriteStatus(f.out)
}
