package engine

import (
	"bytes"
	"compress/zlib"
	"context"
	"crypto/sha1"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"hash"
	"regexp"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/internal/config"
	"github.com/jonnii/trib/internal/protocol"
)

// protocol.Live holds one ref for each stage, saying what is being checked now. It
// travels through the repository like the tags do, so that watching the work
// needs access to the repository and never to the machine doing it.

// beat is how often a report is repeated while checks run. A reader can take one
// that stops for longer than quietAfter to mean that whatever sent it has gone.
const (
	beat       = time.Minute
	quietAfter = 3 * beat
	// settle is how long a report waits for more to say, and between how long one
	// stands before the next, when there is more to say all the time.
	settle  = 100 * time.Millisecond
	between = time.Second
)

// Report is what the machine checking a stage last said about it.
type Report struct {
	Target   string         `json:"target"` // the commit it describes, or empty
	State    string         `json:"state"`  // checking, failed or passed
	Checks   []CheckStatus  `json:"checks"`
	Searches []SearchStatus `json:"searches"`
	Error    string         `json:"error,omitempty"` // why it can't get an answer
	Updated  time.Time      `json:"updated"`
	Timings  []Timing       `json:"timings,omitempty"` // of earlier commits too, newest first
	Outages  []Outage       `json:"outages,omitempty"` // newest first
	Clean    *CleanCheck    `json:"clean,omitempty"`   // the last one, whichever commit that was
	// Short has the checks that turned out to need files they don't declare, with what
	// they asked then. They get all files until that changes.
	Short map[string]string `json:"short,omitempty"`
	// Disproved has passes that were wrong, newest first, and Flaky the checks that failed
	// before they passed.
	Disproved []Disproof `json:"disproved,omitempty"`
	Flaky     []Flake    `json:"flaky,omitempty"`
	// Early has passes that don't count yet, newest first.
	Early []EarlyPass `json:"early,omitempty"`
	// Skipped has the settings in trib.yaml that whatever checks the first stage doesn't
	// know and goes without.
	Skipped []string `json:"skipped,omitempty"`
}

// CheckStatus is how far one check has got on one commit.
type CheckStatus struct {
	TypicalSeconds float64    `json:"typical_seconds,omitempty"`
	Name           string     `json:"name"`
	State          CheckState `json:"state"`              // waiting, running, passed or failed
	Evidence       string     `json:"evidence,omitempty"` // the commit that proves it, if it didn't have to run
	// Reused says that it passed on the same files before and didn't run again, though there is
	// no commit yet that proves it.
	Reused  bool       `json:"reused,omitempty"`
	Started *time.Time `json:"started,omitempty"`
	Seconds float64    `json:"seconds,omitempty"`
	// Tape is what the page can ask trib watch for, to see what the check printed so far.
	Tape string `json:"tape,omitempty"`
	// Tests are those that failed, if its report says so.
	Tests []string `json:"tests,omitempty"`
	// Muted are those that failed although it passed, because somebody muted them.
	Muted []string `json:"muted,omitempty"`
}

// SearchStatus is a hunt for the commit that broke a check.
type SearchStatus struct {
	Check   string `json:"check"`
	Command string `json:"command"`           // and the files it sees, if it declares those
	Among   int    `json:"among"`             // how many commits it could be
	Answer  string `json:"answer,omitempty"`  // empty while still looking
	Culprit string `json:"culprit,omitempty"` // only if the search is sure
	Fix     string `json:"fix,omitempty"`     // what trib is doing about the culprit
}

// reporter publishes a report whenever it changes, without holding up the work
// it describes. A nil reporter does nothing.
type reporter struct {
	mu     sync.Mutex
	stage  string
	shared bool
	report Report
	wake   chan struct{}
	events *recorder
}

func (r *reporter) update(change func(*Report)) {
	if r == nil {
		return
	}
	r.mu.Lock()
	was := r.report
	was.Checks, was.Searches = slices.Clone(was.Checks), slices.Clone(was.Searches)
	change(&r.report)
	r.report.Updated = time.Now()
	events := stageEvents(r.stage, &was, &r.report)
	if r.recorded() {
		if data, err := json.Marshal(r.report); err == nil {
			events = changing(events, strings.TrimPrefix(protocol.Live, protocol.Root)+r.stage, data)
		}
	}
	r.events.record(events...)
	r.mu.Unlock()
	r.poke()
}

// recorded says whether the reports reach the others along with the events. It needs mu.
func (r *reporter) recorded() bool {
	return r.events != nil && r.shared && r.stage != ""
}

// poke makes the publisher send a report.
func (r *reporter) poke() {
	select {
	case r.wake <- struct{}{}:
	default: // it already has something to do, and will see this too
	}
}

// open says which stage the reports are about. They carry on from the timings and
// outages in the last one that another process sent, and from its problem, which it
// may not have lived to see the end of.
func (r *reporter) open(repo Repo, stage string, shared bool) {
	if r == nil {
		return
	}
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.stage != "" {
		return
	}
	last, _ := repo.report(stage) // losing old timings is no reason to stop
	r.stage, r.shared = stage, shared
	r.report.Timings, r.report.Outages, r.report.Error = last.Timings, last.Outages, last.Error
	r.report.Clean, r.report.Short, r.report.Skipped = last.Clean, last.Short, last.Skipped
	r.report.Disproved, r.report.Flaky, r.report.Early = last.Disproved, last.Flaky, last.Early
}

// begin starts a report on a new commit. Searches outlive the commit that
// started them, so they stay.
func (r *reporter) begin(repo Repo, p *plan, shared bool) {
	if r == nil {
		return
	}
	r.open(repo, p.stage.Name, shared)
	r.update(func(rep *Report) {
		rep.Target, rep.State, rep.Error, rep.Checks = p.target, "checking", "", checkStatuses(p.checks)
	})
}

// skips records which settings this version of trib goes without, and says whether that is new.
func (r *reporter) skips(settings []string) (changed bool) {
	if r == nil {
		return false
	}
	r.mu.Lock()
	same := slices.Equal(r.report.Skipped, settings)
	r.mu.Unlock()
	if !same {
		r.update(func(rep *Report) { rep.Skipped = settings })
	}
	return !same
}

// saySkipped says what something goes without, and what helps. Who is what does.
func saySkipped(who string, settings []string) string {
	rest := "it; it needs"
	if len(settings) > 1 {
		rest = "them; they need"
	}
	return fmt.Sprintf("%s doesn't know %s in %s and goes on without %s a newer trib there",
		who, strings.Join(settings, ", "), config.File, rest)
}

// timed records how long the checks that ran on a commit took.
func (r *reporter) timed(commit string) {
	if r == nil {
		return
	}
	r.update(func(rep *Report) {
		timing := Timing{Commit: commit, By: "run", Time: time.Now()}
		for _, c := range rep.Checks {
			if c.Seconds > 0 {
				timing.Checks = append(timing.Checks, CheckTime{c.Name, c.State, c.Seconds})
			}
		}
		if len(timing.Checks) > 0 {
			rep.Timings = newest(append([]Timing{timing}, rep.Timings...))
		}
	})
}

// reset takes back what was said about the commit being checked.
func (r *reporter) reset() {
	r.update(func(rep *Report) {
		*rep = Report{Timings: rep.Timings, Outages: rep.Outages, Clean: rep.Clean, Short: rep.Short, Skipped: rep.Skipped, Disproved: rep.Disproved, Flaky: rep.Flaky, Early: rep.Early}
	})
}

func (r *reporter) state(state string) {
	r.update(func(rep *Report) { rep.State = state })
}

func (r *reporter) check(i int, change func(*CheckStatus)) {
	r.update(func(rep *Report) { change(&rep.Checks[i]) })
}

// search records a search, replacing what was known about the same check.
func (r *reporter) search(s SearchStatus) {
	r.update(func(rep *Report) {
		i := slices.IndexFunc(rep.Searches, func(old SearchStatus) bool { return old.Command == s.Command })
		if i < 0 {
			rep.Searches = append(rep.Searches, s)
		} else {
			rep.Searches[i] = s
		}
	})
}

// problem records why there is no answer, or clears that if err is nil.
func (r *reporter) problem(err error) {
	if r == nil {
		return
	}
	message := ""
	if err != nil {
		message = err.Error()
	}
	r.mu.Lock()
	same := r.report.Error == message
	r.mu.Unlock()
	if !same {
		r.update(func(rep *Report) { rep.Error = message })
	}
}

func checkStatuses(checks []plannedCheck) []CheckStatus {
	statuses := make([]CheckStatus, len(checks))
	for i, c := range checks {
		statuses[i] = CheckStatus{Name: c.name, State: CheckStateWaiting}
		if c.evidence != "" {
			statuses[i].State, statuses[i].Evidence = CheckStatePassed, c.evidence
		}
	}
	return statuses
}

// startReporting publishes reports until the returned function is called, which
// sends the last one. Reports are only for people to look at, so failing to send
// one is worth a mention but never stops the work.
func (t *Trib) startReporting(ctx context.Context) (stop func()) {
	r := &reporter{wake: make(chan struct{}, 1), events: t.events}
	t.live = r
	quit, done := make(chan struct{}), make(chan struct{})
	var sent time.Time
	complained := false
	send := func(ctx context.Context) {
		r.mu.Lock()
		stage, shared, recorded := r.stage, r.shared, r.recorded()
		data, err := json.Marshal(r.report)
		r.mu.Unlock()
		if stage == "" || recorded {
			return
		}
		if err == nil {
			err = t.repo.publish(ctx, protocol.Live+stage, string(data), shared)
			t.page.tell()
		}
		if err != nil && ctx.Err() == nil && !complained {
			fmt.Fprintf(t.out, "couldn't share progress: %v\n", err)
		}
		complained = err != nil
	}
	go func() {
		defer close(done)
		ticker := time.NewTicker(beat)
		defer ticker.Stop()
		for {
			select {
			case <-r.wake:
				// More tends to follow at once, and each report is a push.
				select {
				case <-time.After(max(settle, between-time.Since(sent))):
					send(ctx)
					sent = time.Now()
				case <-quit:
					r.poke() // for the last one
					return
				}
			case <-ticker.C:
				if r.busy() {
					r.update(func(*Report) {})
				}
			case <-quit:
				return
			}
		}
	}()
	return func() {
		close(quit)
		<-done
		if ctx.Err() != nil && r.busy() {
			// Interrupted, so nothing is being checked any more.
			r.reset()
		}
		select {
		case <-r.wake:
			last, cancel := context.WithTimeout(context.WithoutCancel(ctx), 5*time.Second)
			defer cancel()
			send(last)
		default:
		}
	}
}

func (r *reporter) busy() bool {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.report.State == "checking" ||
		slices.ContainsFunc(r.report.Searches, func(s SearchStatus) bool { return s.Answer == "" })
}

// reportFile is where a published report sits in its commit. It isn't in the
// message, because git searches the messages of every ref.
const reportFile = "report.json"

// publish stores a report under a ref, in a commit with no parents. Each one
// replaces the last, so they don't add to the history.
func (r Repo) publish(ctx context.Context, ref, report string, shared bool) error {
	commit, err := r.addReport(ctx, report)
	if err != nil {
		return err
	}
	if shared {
		if _, err := r.commands().Remote(ctx, "push", "--quiet", "--no-verify", "--force", remoteName, commit+":"+ref); err != nil {
			return err
		}
	}
	// The next fetch would do this too, but this way it has nothing to bring.
	defer r.lockRefs()()
	_, err = r.git("update-ref", ref, commit)
	return err
}

const progressSubject = "trib: progress report"

func (r Repo) addReport(ctx context.Context, report string, parents ...string) (string, error) {
	return r.reportCommit(ctx, progressSubject, report, parents...)
}

func (r Repo) reportCommit(ctx context.Context, subject, report string, parents ...string) (string, error) {
	p := reportBatch{repo: r}
	id := p.commit(subject, report, parents...)
	return id, p.store(ctx)
}

// A batch knows each object ID before storage so later commits can
// refer to earlier ones in the same publication.
type reportBatch struct {
	repo    Repo
	newHash func() hash.Hash
	storage reportStorage
}

type reportStorage interface {
	add(kind byte, name string, data, id []byte)
	store(context.Context) error
}

// Simulations substitute storage only for their own disposable repositories.
var newReportStorage = gitReportStorage

func gitReportStorage(r Repo, newHash func() hash.Hash) reportStorage {
	return &reportPack{repo: r, newHash: newHash}
}

func (p *reportBatch) store(ctx context.Context) error {
	if p.storage == nil {
		return nil
	}
	return p.storage.store(ctx)
}

func (p *reportBatch) commit(subject, report string, parents ...string) string {
	if p.newHash == nil {
		p.newHash = sha1.New
		if config, ok := p.repo.shared("config"); ok && usesSHA256.MatchString(config) {
			p.newHash = sha256.New
		}
		p.storage = newReportStorage(p.repo, p.newHash)
	}
	add := func(kind byte, name, content string) []byte {
		data := []byte(content)
		h := p.newHash()
		fmt.Fprintf(h, "%s %d\x00", name, len(data))
		h.Write(data)
		id := h.Sum(nil)
		p.storage.add(kind, name, data, id)
		return id
	}
	blob := add(3, "blob", report)
	tree := add(2, "tree", "100644 "+reportFile+"\x00"+string(blob))
	by := fmt.Sprintf("trib <trib@localhost> %d +0000", time.Now().Unix())
	var before strings.Builder
	for _, parent := range parents {
		before.WriteString("parent " + parent + "\n")
	}
	id := add(1, "commit", fmt.Sprintf("tree %x\n%sauthor %s\ncommitter %s\n\n%s\n", tree, before.String(), by, by, subject))
	return hex.EncodeToString(id)
}

// Git unpacks all the objects for a publication in one call.
type reportPack struct {
	repo    Repo
	data    bytes.Buffer
	objects uint32
	newHash func() hash.Hash
}

func (p *reportPack) add(kind byte, _ string, data, _ []byte) {
	pack := &p.data
	if p.objects == 0 {
		pack.WriteString("PACK")
		binary.Write(pack, binary.BigEndian, [2]uint32{2, 0})
	}
	p.objects++
	size := len(data)
	first := kind<<4 | byte(size&15)
	for size >>= 4; size > 0; size >>= 7 {
		pack.WriteByte(first | 128)
		first = byte(size & 127)
	}
	pack.WriteByte(first)
	pool := &compressors
	if len(data) <= 256 { // trees, most commits and small reports
		pool = &uncompressed
	}
	z := pool.Get().(*zlib.Writer)
	z.Reset(pack)
	z.Write(data)
	z.Close()
	pool.Put(z)
}

func (p *reportPack) store(ctx context.Context) error {
	// The pack header ends with the object count. Include it in the checksum.
	binary.BigEndian.PutUint32(p.data.Bytes()[8:12], p.objects)
	sum := p.newHash()
	sum.Write(p.data.Bytes())
	p.data.Write(sum.Sum(nil))
	_, err := p.repo.commands().Input(ctx, p.data.String(), "unpack-objects", "-q")
	return err
}

// The pack only crosses a local pipe. Favor speed here and let Git choose
// the compression for storage. Keep writers because each has large buffers.
var compressors = reportWriters(zlib.BestSpeed)
var uncompressed = reportWriters(zlib.NoCompression)

func reportWriters(level int) sync.Pool {
	return sync.Pool{New: func() any {
		z, _ := zlib.NewWriterLevel(nil, level)
		return z
	}}
}

var usesSHA256 = regexp.MustCompile(`(?i)objectformat\s*=\s*sha256`)

// report returns what was last published about a stage, or an empty report.
func (r Repo) report(stage string) (rep Report, err error) {
	err = r.readReport(protocol.Live+stage, &rep)
	return rep, err
}

// readReport reads what was last published under a ref, if anything was.
func (r Repo) readReport(ref string, into any) error {
	commit, err := r.ref(ref)
	if err != nil || commit == "" {
		return err
	}
	data, err := r.git("cat-file", "blob", commit+":"+reportFile)
	if err != nil {
		return err
	}
	if err := json.Unmarshal([]byte(data), into); err != nil {
		return fmt.Errorf("reading %s: %w", ref, err)
	}
	return nil
}
