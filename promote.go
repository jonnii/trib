package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/jonnii/trib/adapter"
)

// A promotion goes through the repository, like all that trib says. Whoever decides puts
// an Ask under a ref, and the machine that runs trib watch has an adapter deploy it. So
// deciding takes no access to that machine or to where things run, and what came of it
// is there even if trib deploys itself and starts again halfway.
const (
	promoteRefs = "refs/trib/promote/"
	askRefs     = promoteRefs + "asked/" // holds the last Ask for each stage
	doneRefs    = promoteRefs + "done/"  // holds a PromotionReport for each stage
)

const (
	// askFresh is how old a promotion can be when trib first sees it. Nobody expects one
	// from yesterday to start because a machine is back.
	askFresh = 15 * time.Minute
	// deployLimit is how long a deployment gets.
	deployLimit = 30 * time.Minute
	// silentLimit is how long the adapter can fail to answer before a deployment starts.
	silentLimit = 5 * time.Minute
	// keepPromotions is how many a report has.
	keepPromotions = 50
)

// Ask is what a person decided: to put this commit in place of that one.
type Ask struct {
	Commit string    `json:"commit"`
	From   string    `json:"from"` // what they saw running there, or empty if that wasn't known
	By     string    `json:"by"`   // who they said they are
	Time   time.Time `json:"time"`
}

// Promotion is an Ask and what came of it.
type Promotion struct {
	Ask
	ID string `json:"id"` // of the commit that holds the Ask
	// State is deploying, done, failed or refused. Done means that it runs there, and
	// not that it passed the stage's checks.
	State    string     `json:"state"`
	Why      string     `json:"why,omitempty"`
	URL      string     `json:"url,omitempty"`     // where to follow the deployment
	Accepted time.Time  `json:"accepted"`          // when trib saw it
	Started  bool       `json:"started,omitempty"` // whether the adapter has begun
	Ended    *time.Time `json:"ended,omitempty"`
}

// PromotionReport is what the machine that deploys last said about a stage.
type PromotionReport struct {
	Past []Promotion `json:"past"` // newest first
}

func (r Repo) promotions(stage string) (rep PromotionReport, err error) {
	err = r.readReport(doneRefs+stage, &rep)
	return rep, err
}

// ask records that somebody decided to promote a commit, and returns the ID of that.
func (t *Trib) ask(ctx context.Context, stage string, a Ask) (string, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	if err := t.repo.publish(ctx, askRefs+stage, string(data), true); err != nil {
		return "", err
	}
	return t.repo.ref(askRefs + stage)
}

// Promote shows what a promotion would change. If from is given, it also asks for it,
// as long as that is still what runs there, and waits until it is there and was checked.
func (t *Trib) Promote(ctx context.Context, branch, stage, commit, from string, asJSON, wait bool, limit, every time.Duration) error {
	ref, shared, err := t.sync(ctx, branch)
	if err != nil {
		return err
	}
	m, err := t.Manifest(ref, stage, commit)
	if err != nil {
		return err
	}
	if from == "" {
		if asJSON {
			enc := json.NewEncoder(t.out)
			enc.SetIndent("", "  ")
			return enc.Encode(m)
		}
		m.say(t.out)
		rep, err := t.repo.promotions(stage)
		if err != nil {
			return err
		}
		if len(rep.Past) > 0 {
			fmt.Fprintf(t.out, "\nlast time: %s\n", rep.Past[0])
		}
		switch {
		case m.Refused != "":
			fmt.Fprintf(t.out, "\nit can't be promoted: %s\n", m.Refused)
		case m.From != m.To.SHA && t.deploys(ref, stage) != nil:
			fmt.Fprintf(t.out, "\ndeploy %s your usual way, and trib checks it there\n", short(m.To.SHA))
		case m.From != m.To.SHA && shared:
			seen := "unknown"
			if m.From != "" {
				seen = short(m.From)
			}
			fmt.Fprintf(t.out, "\nto do it:\n  trib promote -from %s %s %s\nto see every line:\n  git diff %s %s\n", seen, stage, short(m.To.SHA), seen, short(m.To.SHA))
		}
		return nil
	}
	if commit == "" {
		return errors.New("say which commit to promote, such as trib promote -from 1a2b3c4d production 5e6f7a8b; without -from, trib promote shows what there is")
	}
	if !shared {
		return fmt.Errorf("promoting needs a remote named %s, where trib watch hears of it", remoteName)
	}
	if err := t.deploys(ref, stage); err != nil {
		return err
	}
	if m.Refused != "" {
		return errors.New(m.Refused)
	}
	if from == "unknown" {
		from = ""
	} else if from, err = t.repo.commit(from); err != nil {
		return err
	}
	if from != m.From {
		return fmt.Errorf("%s runs %s now, so look again with trib promote %s", stage, short(m.From), stage)
	}
	who, _ := t.repo.git("var", "GIT_AUTHOR_IDENT")
	who, _, _ = strings.Cut(who, " <")
	asked := Ask{Commit: m.To.SHA, From: m.From, By: who, Time: time.Now()}
	rep, err := t.repo.promotions(stage)
	if err != nil {
		return err
	}
	var id string
	if waiting, last, err := t.asked(stage); err != nil {
		return err
	} else if waiting != "" && last.Commit == asked.Commit && rep.answer(waiting).Ended == nil && time.Since(last.Time) < deployLimit {
		id = waiting // the same command goes on waiting
	} else if len(rep.Past) > 0 && m.From == m.To.SHA && rep.Past[0].State == "done" {
		fmt.Fprintf(t.out, "%s already runs %s\n", stage, short(m.To.SHA))
		return nil
	} else if id, err = t.ask(ctx, stage, asked); err != nil {
		return err
	} else {
		fmt.Fprintf(t.out, "asked for %s on %s\n", short(m.To.SHA), stage)
	}
	if !wait {
		fmt.Fprintf(t.out, "not waiting; trib status says how it goes\n")
		return nil
	}
	if limit > 0 {
		var cancel context.CancelFunc
		ctx, cancel = context.WithTimeout(ctx, limit)
		defer cancel()
	}
	return t.awaitPromotion(ctx, branch, stage, m.To.SHA, id, every)
}

// errRefused and errPromoting end trib promote if its answer isn't yes.
var (
	errRefused   = errors.New("it wasn't promoted")
	errPromoting = errors.New("still under way; run the same command again to go on waiting")
)

// asked returns the last Ask for a stage, and its ID.
func (t *Trib) asked(stage string) (id string, a Ask, err error) {
	if id, err = t.repo.ref(askRefs + stage); err != nil || id == "" {
		return "", a, err
	}
	return id, a, t.repo.readReport(askRefs+stage, &a)
}

// answer returns what came of an Ask, which is empty if nothing did yet.
func (r PromotionReport) answer(id string) Promotion {
	if i := slices.IndexFunc(r.Past, func(p Promotion) bool { return p.ID == id }); i >= 0 {
		return r.Past[i]
	}
	return Promotion{}
}

// deploys says why trib can't put anything in a stage's environment, if it can't.
func (t *Trib) deploys(ref, name string) error {
	config, err := t.repo.config(ref)
	if err != nil {
		return err
	}
	stage, err := config.stage(name)
	if err != nil {
		return err
	}
	if stage.Deploy == "" {
		return fmt.Errorf("trib doesn't deploy to %s: its stage in %s names no adapter with deploy", name, configFile)
	}
	return nil
}

func (t *Trib) awaitPromotion(ctx context.Context, branch, stage, commit, id string, every time.Duration) error {
	said := ""
	say := func(format string, args ...any) {
		if s := fmt.Sprintf(format, args...); s != said {
			fmt.Fprintln(t.out, s)
			said = s
		}
	}
	for {
		ref, shared, err := t.sync(ctx, branch)
		if err == nil {
			var rep PromotionReport
			if rep, err = t.repo.promotions(stage); err == nil {
				p := rep.answer(id)
				switch p.State {
				case "":
					say("waiting for trib watch to pick it up")
				case "deploying":
					say("%s", p)
				case "done":
					s, err := t.stageNow(ref, stage, shared)
					switch {
					case err != nil:
						return err
					case s.State == "failed":
						fmt.Fprintf(t.out, "%s runs %s, but it fails its checks there; trib explain has the output\n", stage, short(commit))
						if p.From != "" && p.From != commit {
							fmt.Fprintf(t.out, "to go back:\n  trib promote -from %s %s %s\n", short(commit), stage, short(p.From))
						}
						return errChecksFailed
					case s.State == "passed" && s.Environment.Running == commit:
						fmt.Fprintf(t.out, "%s runs %s, and it passed there\n", stage, short(commit))
						return nil
					}
					say("%s runs %s, and trib is checking it", stage, short(commit))
				default:
					fmt.Fprintln(t.out, p)
					return errRefused
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			say("can't tell how it goes: %v", err)
		}
		select {
		case <-ctx.Done():
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return errPromoting
			}
			return ctx.Err()
		case <-time.After(every):
		}
	}
}

func (t *Trib) stageNow(ref, name string, shared bool) (*StageSnapshot, error) {
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	stage, err := config.stage(name)
	if err != nil {
		return nil, err
	}
	return t.stageSnapshot(head, config, stage)
}

func (p Promotion) String() string {
	who := ""
	if p.By != "" {
		who = ", asked by " + p.By
	}
	s := map[string]string{
		"deploying": "deploying " + short(p.Commit),
		"done":      "deployed " + short(p.Commit),
		"failed":    "deploying " + short(p.Commit) + " failed",
		"refused":   short(p.Commit) + " was refused",
	}[p.State]
	s += who
	if p.Ended != nil {
		s += ", " + p.Ended.Local().Format("2006-01-02 15:04")
	}
	if p.Why != "" {
		s += ": " + p.Why
	}
	if p.URL != "" && p.State != "done" {
		s += "\n  " + p.URL
	}
	return s
}

// promoter carries out what people ask for. It works apart from the rest of Watch, because
// going back can't wait for checks to finish, or until production answers again.
type promoter struct {
	*Trib
	branch string
	page   *pageAsks
	said   string // the last problem, so that it is only mentioned once
}

// startPromoting does that until ctx is cancelled. The returned function waits for the end.
func (t *Trib) startPromoting(ctx context.Context, branch string, every time.Duration) (wait func()) {
	p := &promoter{Trib: newTrib(t.repo, t.backend, t.out), branch: branch, page: t.page}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for {
			err := p.round(ctx, every)
			problem := ""
			if err != nil {
				problem = err.Error()
			}
			if problem != "" && problem != p.said && ctx.Err() == nil {
				fmt.Fprintf(p.out, "can't promote: %s\n", problem)
			}
			p.said = problem
			select {
			case <-ctx.Done():
				return
			case <-time.After(every):
			}
		}
	}()
	return func() { <-done }
}

func (p *promoter) round(ctx context.Context, every time.Duration) error {
	ref := remoteName + "/" + p.branch
	config, err := p.repo.config(ref)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(config.Stages, func(s Stage) bool { return s.Deploy != "" }) {
		return nil
	}
	// The rest of Watch fetches too, unless it is busy with something.
	if p.repo.fetchedWithin(2 * every) {
		// what is here is new enough
	} else if err := p.repo.fetch(ctx, p.branch); err != nil {
		return err
	}
	var errs []error
	if err := p.collect(ctx, config); err != nil {
		errs = append(errs, err)
	}
	for _, stage := range config.Stages {
		if stage.Deploy != "" {
			if err := p.advance(ctx, config, ref, stage); err != nil {
				errs = append(errs, fmt.Errorf("%s: %w", stage.Name, err))
			}
		}
	}
	return errors.Join(errs...)
}

// advance takes the last Ask for a stage one step further, if it isn't over.
func (p *promoter) advance(ctx context.Context, config *Config, ref string, stage Stage) error {
	id, asked, err := p.asked(stage.Name)
	if err != nil || id == "" {
		return err
	}
	rep, err := p.repo.promotions(stage.Name)
	if err != nil {
		return err
	}
	now := rep.answer(id)
	if now.Ended != nil {
		return nil
	}
	was := now
	if now.ID == "" {
		now = Promotion{Ask: asked, ID: id, State: "deploying", Accepted: time.Now().UTC()}
		why, err := p.refuse(config, ref, stage, asked)
		if err != nil {
			return err
		}
		if why != "" {
			now.end("refused", why)
		} else if len(rep.Past) > 0 && rep.Past[0].Ended == nil {
			rep.Past[0].end("failed", "somebody asked for "+short(asked.Commit)+" instead")
		}
		rep.Past = append([]Promotion{now}, rep.Past...)
		rep.Past = rep.Past[:min(len(rep.Past), keepPromotions)]
		// This has to be known before anything starts, or trib would start it again.
		if err := p.report(ctx, stage, rep); err != nil {
			return err
		}
		fmt.Fprintf(p.out, "%s: %s\n", stage.Name, now)
		if now.Ended != nil {
			return nil
		}
		was = now
	}
	var answer adapter.DeployAnswer
	err = p.repo.askAdapter(ctx, "trib-deploy-"+stage.Deploy, adapter.DeployRequest{Version: adapter.Version, Ask: "deploy",
		Stage: stage.Name, Commit: now.Commit, Since: now.Accepted}, &answer)
	if ctx.Err() != nil {
		return nil // whoever comes next goes on from here
	}
	if err == nil && !slices.Contains([]string{adapter.Deploying, adapter.Deployed, adapter.Failed}, answer.State) {
		err = fmt.Errorf("trib-deploy-%s gave an answer that isn't right: state %q", stage.Deploy, answer.State)
	}
	waited := time.Since(now.Accepted)
	switch {
	case err != nil:
		now.Why = err.Error()
		if !now.Started && waited > silentLimit {
			now.end("failed", now.Why)
		}
	case answer.State == adapter.Failed:
		now.Started, now.URL = true, answer.URL
		now.end("failed", answer.Why)
	default:
		now.Started, now.URL, now.Why = true, answer.URL, answer.Why
		if answer.State == adapter.Deployed {
			if running, err := running(ctx, stage); err != nil {
				now.Why = err.Error()
			} else if running != now.Commit {
				now.Why = fmt.Sprintf("%s says it is there, but the environment says that it runs %s", stage.Deploy, short(running))
			} else {
				now.end("done", "")
			}
		}
	}
	if now.Ended == nil && waited > deployLimit {
		now.end("failed", strings.TrimSuffix(fmt.Sprintf("it took more than %s: %s", deployLimit, now.Why), ": "))
	}
	if now == was {
		return nil
	}
	rep.Past[slices.IndexFunc(rep.Past, func(o Promotion) bool { return o.ID == id })] = now
	if now.State != was.State || now.Why != was.Why {
		fmt.Fprintf(p.out, "%s: %s\n", stage.Name, now)
	}
	return p.report(ctx, stage, rep)
}

func (p *Promotion) end(state, why string) {
	now := time.Now().UTC()
	p.State, p.Why, p.Ended = state, why, &now
}

func (p *promoter) report(ctx context.Context, stage Stage, rep PromotionReport) error {
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	return p.repo.publish(ctx, doneRefs+stage.Name, string(data), true)
}

// refuse says why something can't be promoted, if it can't. Whoever asked was told the same,
// but anyone who can push could have asked in another way.
func (p *promoter) refuse(config *Config, ref string, stage Stage, a Ask) (string, error) {
	if !isID(a.Commit) {
		return "it doesn't name a commit in full", nil
	}
	if age := time.Since(a.Time); age > askFresh || age < -askFresh {
		return "it was asked for at " + a.Time.Local().Format("2006-01-02 15:04") + ", so look again and ask again", nil
	}
	line, err := p.repo.mainline(ref)
	if err != nil {
		return "", err
	}
	before, _ := config.before(stage)
	_, passed, err := p.repo.tag(before.Tag())
	if err != nil {
		return "", err
	}
	if why := refusal(line, before, passed, a.Commit, ref); why != "" {
		return why, nil
	}
	_, now, err := p.repo.tag(stage.EnvironmentTag())
	if err != nil {
		return "", err
	}
	if now != a.From {
		return fmt.Sprintf("%s runs %s now, which isn't what it ran when this was asked for", stage.Name, short(now)), nil
	}
	return "", nil
}

// StageAsk is an Ask for one of several stages.
type StageAsk struct {
	Stage string `json:"stage"`
	Ask
}

// pageAsks is where trib watch hears what people decided on the page. The page can't write
// to the repository, and trib watch listens to nobody, so it asks.
type pageAsks struct {
	url, password string
}

func newPageAsks(page, password string) (*pageAsks, error) {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.Scheme != "https" && !(u.Scheme == "http" && loopback(u.Hostname())) {
		return nil, fmt.Errorf("-page needs an https address, not %q", page)
	}
	if password == "" {
		return nil, fmt.Errorf("-page needs the page's password, in %s", passwordVariable)
	}
	return &pageAsks{strings.TrimSuffix(page, "/") + askedPath, password}, nil
}

// pageClient doesn't follow redirects, since it brings the password along.
var pageClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *promoter) collect(ctx context.Context, config *Config) error {
	if p.page == nil {
		return nil
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.page.url, nil)
	if err != nil {
		return err
	}
	req.SetBasicAuth("trib-watch", p.page.password)
	res, err := pageClient.Do(req)
	if err != nil {
		return fmt.Errorf("asking the page: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return fmt.Errorf("asking the page: it answered %s", res.Status)
	}
	var asks []StageAsk
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(&asks); err != nil {
		return fmt.Errorf("asking the page: %w", err)
	}
	for _, a := range asks {
		stage, err := config.stage(a.Stage)
		if err != nil || a.Stage == "" || stage.Deploy == "" {
			continue
		}
		_, last, err := p.asked(a.Stage)
		if err != nil {
			return err
		}
		if !a.Time.After(last.Time) {
			continue // it was collected before, or somebody asked for something else since
		}
		if _, err := p.ask(ctx, a.Stage, a.Ask); err != nil {
			return err
		}
	}
	return nil
}

// askedPath is where the page has what people decided there.
const askedPath = "/asked.json"

// collectedWithin is how recently trib watch has to have asked the page for the page to
// let people promote. Otherwise nothing would come of it.
const collectedWithin = time.Minute

// desk holds what people decided on the page until trib watch has collected it.
type desk struct {
	mu        sync.Mutex
	asks      map[string]Ask // by stage
	collected time.Time
}

func (d *desk) open() bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	return time.Since(d.collected) < collectedWithin
}

func (d *desk) take() []StageAsk {
	d.mu.Lock()
	defer d.mu.Unlock()
	d.collected = time.Now()
	asks := []StageAsk{}
	for stage, a := range d.asks {
		if time.Since(a.Time) > askFresh {
			delete(d.asks, stage)
			continue
		}
		asks = append(asks, StageAsk{stage, a})
	}
	return asks
}

// waiting returns what a snapshot says nothing about yet.
func (d *desk) waiting(s *Snapshot) (asks []StageAsk) {
	if s == nil {
		return nil
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	for _, stage := range s.Stages {
		a, ok := d.asks[stage.Name]
		if e := stage.Environment; ok && e != nil && time.Since(a.Time) < askFresh &&
			!slices.ContainsFunc(e.Promotions, func(p Promotion) bool { return !p.Time.Before(a.Time) }) {
			asks = append(asks, StageAsk{stage.Name, a})
		}
	}
	return asks
}

func (d *desk) put(stage string, a Ask) {
	d.mu.Lock()
	defer d.mu.Unlock()
	if d.asks == nil {
		d.asks = map[string]Ask{}
	}
	d.asks[stage] = a
}
