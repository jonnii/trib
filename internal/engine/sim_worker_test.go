package engine

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonnii/trib/adapter"
)

// workplace is where simulated workers reach a watcher. It takes the place of the network,
// because the clock of a simulation doesn't wait for a real one.
type workplace struct {
	calls  chan net.Conn
	closed chan struct{}
	close  func()
}

func newWorkplace() *workplace {
	p := &workplace{calls: make(chan net.Conn), closed: make(chan struct{})}
	p.close = sync.OnceFunc(func() { close(p.closed) })
	return p
}

func (p *workplace) Accept() (net.Conn, error) {
	select {
	case c := <-p.calls:
		return c, nil
	case <-p.closed:
		return nil, net.ErrClosed
	}
}

func (p *workplace) Close() error   { p.close(); return nil }
func (p *workplace) Addr() net.Addr { return &net.UnixAddr{Name: "watcher"} }

func (p *workplace) call() (net.Conn, error) {
	here, there := net.Pipe()
	select {
	case p.calls <- there:
		return here, nil
	case <-p.closed:
		return nil, errNet
	}
}

// employ makes a watcher leave its checks to workers, until closed is called.
func (w *world) employ(t *Trib) (closed func()) {
	at := newWorkplace()
	pool := newPool(t.repo, testPassword, countLost{t.out, w})
	if w.workers.Min < w.workers.Max {
		w.workerJobs.Add(1)
		pool.scale = func(ctx context.Context) {
			defer w.workerJobs.Done()
			pool.keep(ctx, w.workers, w.askWorkers)
		}
	}
	t.backend = pool
	server := &http.Server{Handler: pool, ErrorLog: log.New(io.Discard, "", 0)}
	w.mu.Lock()
	w.workplace = at
	w.mu.Unlock()
	go server.Serve(at)
	return func() { server.Close() }
}

// countLost counts the jobs that a watcher takes back from a worker.
type countLost struct {
	io.Writer
	*world
}

func (c countLost) Write(p []byte) (int, error) {
	if _, why, ok := strings.Cut(string(p), "  lost  "); ok {
		c.count("jobs lost:" + why[strings.Index(why, ",")+1:len(why)-1])
	}
	return c.Writer.Write(p)
}

// machine is a worker's end of its connections to the watcher.
type machine struct {
	*world
	mu     sync.Mutex
	lines  map[*line]bool
	frozen chan struct{} // closed when it thaws, or nil
	slow   atomic.Int32
}

// line is one of the connections.
type line struct {
	net.Conn
	m      *machine
	closed chan struct{}
	close  func()
}

func (m *machine) dial(context.Context, string, string) (net.Conn, error) {
	m.world.mu.Lock()
	at := m.workplace
	m.world.mu.Unlock()
	if at == nil {
		return nil, errNet
	}
	c, err := at.call()
	if err != nil {
		return nil, err
	}
	l := &line{Conn: c, m: m, closed: make(chan struct{})}
	l.close = sync.OnceFunc(func() { close(l.closed) })
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lines[l] = true
	return l, nil
}

func (l *line) Close() error {
	l.close()
	l.m.mu.Lock()
	delete(l.m.lines, l)
	l.m.mu.Unlock()
	return l.Conn.Close()
}

// wait holds up what goes over the line while nothing gets through.
func (l *line) wait() {
	l.m.mu.Lock()
	frozen := l.m.frozen
	l.m.mu.Unlock()
	if frozen != nil {
		select {
		case <-frozen:
		case <-l.closed:
		}
	}
}

func (l *line) Read(p []byte) (int, error) {
	n, err := l.Conn.Read(p)
	l.wait()
	return n, err
}

func (l *line) Write(p []byte) (int, error) {
	l.wait()
	return l.Conn.Write(p)
}

// freeze lets nothing through in either direction, until the returned function is called.
func (m *machine) freeze() (thaw func()) {
	frozen := make(chan struct{})
	m.mu.Lock()
	m.frozen = frozen
	m.mu.Unlock()
	return sync.OnceFunc(func() {
		m.mu.Lock()
		m.frozen = nil
		m.mu.Unlock()
		close(frozen)
	})
}

// connected says whether git could reach the watcher.
func (m *machine) connected() bool {
	m.world.mu.Lock()
	defer m.world.mu.Unlock()
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.workplace == nil || m.frozen != nil {
		return false
	}
	select {
	case <-m.workplace.closed:
		return false
	default:
		return true
	}
}

// cut ends all connections.
func (m *machine) cut() {
	m.mu.Lock()
	lines := make([]*line, 0, len(m.lines))
	for l := range m.lines {
		lines = append(lines, l)
	}
	m.mu.Unlock()
	for _, l := range lines {
		l.Close()
	}
}

// askWorkers can fail before or after applying a change. Repeating a request
// whose reply got lost must leave the machines already started alone.
func (w *world) askWorkers(want int) (adapter.WorkersAnswer, error) {
	w.mu.Lock()
	have := len(w.machines)
	if want == have {
		w.mu.Unlock()
		return adapter.WorkersAnswer{Have: have}, nil
	}
	w.nth["resize"]++
	n := w.nth["resize"]
	w.mu.Unlock()
	if w.workerFaults {
		switch pick(w.seed, "resize", n) % 10 {
		case 0:
			w.count("worker adapter errors")
			return adapter.WorkersAnswer{}, errors.New("worker service unavailable")
		case 1:
			w.count("worker requests refused")
			return adapter.WorkersAnswer{Have: have, Why: "worker service is busy"}, nil
		case 2:
			w.resize(want)
			w.count("worker replies lost")
			return adapter.WorkersAnswer{}, errNet
		}
	}
	w.resize(want)
	return adapter.WorkersAnswer{Have: want}, nil
}

// resize stands in for the workers adapter. The machines outlive the watcher.
// Give replacements fresh names and clones even if their predecessors are still exiting.
func (w *world) resize(want int) {
	w.mu.Lock()
	defer w.mu.Unlock()
	if w.ctx.Err() != nil {
		return
	}
	if want > len(w.machines) && want > w.workers.Min {
		w.seen["worker scale-ups"]++
	} else if want < len(w.machines) {
		w.seen["worker scale-downs"]++
	}
	for len(w.machines) < want {
		ctx, stop := context.WithCancel(w.ctx)
		w.machines = append(w.machines, stop)
		first := len(w.machines) == 1
		who := fmt.Sprint("worker", w.nextMachine)
		w.nextMachine++
		w.workerJobs.Go(func() { w.worker(ctx, who, first) })
	}
	for len(w.machines) > want {
		last := len(w.machines) - 1
		w.machines[last]()
		w.machines = w.machines[:last]
	}
}

// The first machine takes all kinds of work, so that nothing waits for somebody
// who never comes. It can still crash, get slow or lose its connection.
func (w *world) worker(lifetime context.Context, who string, first bool) {
	// Stagger the first connection just like later reconnects. Otherwise
	// workers race each other and the watcher's listener at the same instant.
	if !w.sleepContext(lifetime, 0, who) {
		return
	}
	take := map[string]int{Other: 1 + int(pick(w.seed, who, "other")%2)}
	if !first {
		take = []map[string]int{{"fast": 2}, {"fast": 2, "slow": 1}, take}[pick(w.seed, who, "take")%3]
	}
	if w.workerFaults && w.chance(25, who, "late start") {
		w.count("slow worker starts")
		if !w.sleepContext(lifetime, scaleSlow+time.Minute, who) {
			return
		}
	}
	var p *party
	for n := 0; lifetime.Err() == nil; n++ {
		if p == nil || w.chance(30, who, "new clone", n) {
			if p != nil {
				os.RemoveAll(p.repo.Dir)
			}
			p = w.join(who)
		} else {
			p = &party{world: w, name: who, repo: p.repo}
			parties.Store(p.repo.Dir, p)
		}
		// It can finish what it has after it was sent home.
		ctx, cancel := context.WithCancel(w.ctx)
		m := &machine{world: w, lines: map[*line]bool{}}
		m.slow.Store(1)
		out := &voice{world: w, who: who}
		transport := &http.Transport{DialContext: m.dial}
		shop := &workshop{Trib: newTrib(p.repo, simBackend{p, func() int { return int(m.slow.Load()) }}, out),
			client: &http.Client{Transport: transport}, password: testPassword, base: "http://watcher", beat: workBeat, callFor: workCall,
			offer: Offer{Name: fmt.Sprintf("%s-%d", who, n), Take: take, Most: 2, On: p.on(), Steps: true}}
		p.die = func() { cancel(); m.cut() }
		p.connected = m.connected
		done := make(chan struct{})
		closing, last := context.WithCancel(ctx)
		go func() { defer close(done); shop.run(ctx, closing) }()
		w.trouble(lifetime, p, m, n)
		if pick(w.seed, who, "finishes", n)%2 == 0 {
			last()
			select {
			case <-done:
			case <-time.After(10 * time.Minute):
			}
		}
		last()
		cancel()
		m.mu.Lock()
		if m.frozen != nil {
			w.fail("%s is still cut off", who)
		}
		m.mu.Unlock()
		<-done
		transport.CloseIdleConnections()
		if !w.sleepContext(lifetime, time.Duration(pick(w.seed, who, "down", n)%uint64(4*time.Minute)), who) {
			return
		}
	}
}

// trouble is what happens to a worker until it stops or crashes.
func (w *world) trouble(lifetime context.Context, p *party, m *machine, n int) {
	draw := func(what string, k int, most time.Duration) time.Duration {
		return time.Duration(pick(w.seed, p.name, n, what, k) % uint64(most))
	}
	for k := 0; ; k++ {
		if !w.sleepContext(lifetime, 20*time.Second+draw("calm", k, 5*time.Minute), p.name) {
			return
		}
		switch pick(w.seed, p.name, n, "trouble", k) % 6 {
		case 0:
			w.count("workers stopped")
			w.say(p.name, "is stopped")
			return
		case 1:
			p.kill("work")
			return
		case 2:
			w.count("workers slowed down")
			m.slow.Store(int32(2 + pick(w.seed, p.name, n, "slow", k)%8))
			w.sleepContext(lifetime, draw("slowness", k, 5*time.Minute), p.name)
			m.slow.Store(1)
		case 3:
			w.count("workers hung up")
			w.say(p.name, "loses its connections")
			m.cut()
		default:
			w.count("workers cut off")
			w.say(p.name, "is cut off")
			thaw := m.freeze()
			w.sleepContext(lifetime, draw("silence", k, 90*time.Second), p.name)
			thaw()
			w.say(p.name, "is back")
		}
	}
}

// With no clients, verifying the initial commit is enough to wake the workers.
// The watcher should send them all home again once the checks have passed.
func TestSimulatedWorkersScaleToZero(t *testing.T) {
	w := simulate(t, simOptions{seed: 65, workers: Scale{0, 2}, declared: true})
	for _, wrong := range w.wrong {
		t.Error(wrong)
	}
	if w.seen["worker scale-ups"] == 0 || w.seen["worker scale-downs"] == 0 || len(w.machines) != 0 {
		t.Errorf("got %d workers after %v", len(w.machines), w.seen)
	}
}

// The adapter fails, refuses the retry, then loses the reply after starting a
// worker. Its first job errors and the first attempt to scale down fails too.
func TestQueueRecoversFromWorkerErrors(t *testing.T) {
	t.Parallel()
	w := simulate(t, simOptions{seed: 89907, workers: Scale{0, 1}, workerFaults: true, clients: 1, works: 1})
	for _, wrong := range w.wrong {
		t.Error(wrong)
	}
	if w.nextMachine != 1 {
		t.Errorf("started %d machines after losing the reply, want one", w.nextMachine)
	}
	for what, least := range map[string]int{
		"slow worker starts":    1,
		"worker adapter errors": 2, "worker requests refused": 1, "worker replies lost": 1,
		"jobs lost: worker ran out of disk space": 1, "landed": 1, "worker scale-downs": 1,
	} {
		if w.seen[what] < least {
			t.Errorf("expected at least %d %s, got %v", least, what, w.seen)
		}
	}
}
