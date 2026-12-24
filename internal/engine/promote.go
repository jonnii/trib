package engine

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"github.com/jonnii/trib/adapter"
	"github.com/jonnii/trib/internal/protocol"

	cfg "github.com/jonnii/trib/internal/config"
)

// A promotion goes through the repository, like all that trib says. Whoever decides puts
// an Ask under a ref, and the machine that runs trib watch has an adapter deploy it. So
// deciding takes no access to that machine or to where things run, and what came of it
// is there even if trib deploys itself and starts again halfway.

const (
	// AskFresh is how old a promotion can be when trib first sees it. Nobody expects one
	// from yesterday to start because a machine is back.
	AskFresh = 15 * time.Minute
	// deployLimit is how long a deployment gets.
	deployLimit = 30 * time.Minute
	// silentLimit is how long the adapter can fail to answer before a deployment starts.
	silentLimit = 5 * time.Minute
	// keepPromotions is how many a report has.
	keepPromotions = 50
	// strayEvery is how often trib asks whether everything still runs what was promoted.
	strayEvery = 2 * time.Minute
)

// Ask is what a person decided: to put this commit in place of that one.
type Ask struct {
	Commit string    `json:"commit"`
	From   string    `json:"from"` // what they saw running there, or empty if that wasn't known
	By     string    `json:"by"`   // who they said they are
	Time   time.Time `json:"time"`
}

type PromotionState string

const (
	PromotionStateDeploying PromotionState = "deploying"
	PromotionStateDone      PromotionState = "done"
	PromotionStateFailed    PromotionState = "failed"
	PromotionStateRefused   PromotionState = "refused"
)

// Promotion is an Ask and what came of it.
type Promotion struct {
	Ask
	ID string `json:"id"` // of the commit that holds the Ask
	// State is deploying, done, failed or refused. Done means that it runs there, and
	// not that it passed the stage's checks.
	State    PromotionState `json:"state"`
	Why      string         `json:"why,omitempty"`
	URL      string         `json:"url,omitempty"`     // where to follow the deployment
	Accepted time.Time      `json:"accepted"`          // when trib saw it
	Started  bool           `json:"started,omitempty"` // whether the adapter has begun
	Ended    *time.Time     `json:"ended,omitempty"`
}

// PromotionReport is what the machine that deploys last said about a stage.
type PromotionReport struct {
	Past []Promotion `json:"past"` // newest first
	// Strays are the services that run something else than the last promotion put there.
	Strays []Stray `json:"strays,omitempty"`
}

// Stray is a service that runs a commit that nobody promoted, as after a change to its
// settings that made a tool deploy it again.
type Stray struct {
	Service string    `json:"service"`
	Commit  string    `json:"commit"`
	Wants   string    `json:"wants"` // what was promoted
	Since   time.Time `json:"since"` // when trib noticed
}

func (s Stray) String() string {
	return fmt.Sprintf("%s runs %s there, which nobody promoted; the last promotion was of %s", s.Service, short(s.Commit), short(s.Wants))
}

func (r Repo) promotions(stage string) (rep PromotionReport, err error) {
	err = r.readReport(protocol.Done+stage, &rep)
	return rep, err
}

// ask records that somebody decided to promote a commit, and returns the ID of that.
func (t *Trib) ask(ctx context.Context, stage string, a Ask) (string, error) {
	data, err := json.Marshal(a)
	if err != nil {
		return "", err
	}
	if err := t.repo.publish(ctx, protocol.Asked+stage, string(data), true); err != nil {
		return "", fmt.Errorf("couldn't ask for it, so nothing was promoted. If only branches can be pushed from here, promote it on trib's page: %w", err)
	}
	return t.repo.ref(protocol.Asked + stage)
}

type PromoteOptions struct {
	Branch string
	Stage  string
	Commit string
	From   string
	Wait   WaitOptions
}

// PromotionPreview describes what would change, and whether TRIB can
// deploy it from this checkout. A preview never requests a deployment.
type PromotionPreview struct {
	*Manifest
	Shared      bool
	DeployError error // why there is no deploy adapter, if any
}

func (t *Trib) PreviewPromotion(ctx context.Context, opts PromoteOptions) (*PromotionPreview, error) {
	ref, shared, err := t.sync(ctx, opts.Branch)
	if err != nil {
		return nil, err
	}
	m, err := t.Manifest(ref, opts.Stage, opts.Commit)
	if err != nil {
		return nil, err
	}
	return &PromotionPreview{Manifest: m, Shared: shared, DeployError: t.deploys(ref, opts.Stage)}, nil
}

// LastPromotion returns the most recent attempt, or nil if there was none.
func (t *Trib) LastPromotion(stage string) (*Promotion, error) {
	rep, err := t.repo.promotions(stage)
	if err != nil || len(rep.Past) == 0 {
		return nil, err
	}
	return &rep.Past[0], nil
}

// Promote checks what is running against From before asking the watcher
// to deploy the requested commit. Use PreviewPromotion to inspect it first.
func (t *Trib) Promote(ctx context.Context, opts PromoteOptions) error {
	branch, stage, commit, from := opts.Branch, opts.Stage, opts.Commit, opts.From
	wait := opts.Wait
	if from == "" {
		return errors.New("say what this promotion replaces with -from")
	}
	m, err := t.PreviewPromotion(ctx, opts)
	if err != nil {
		return err
	}
	if commit == "" {
		return errors.New("say which commit to promote, such as trib promote -from 1a2b3c4d production 5e6f7a8b; without -from, trib promote shows what there is")
	}
	if !m.Shared {
		return fmt.Errorf("promoting needs a remote named %s, where trib watch hears of it", remoteName)
	}
	if m.DeployError != nil {
		return m.DeployError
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
	} else if len(rep.Past) > 0 && m.From == m.To.SHA && rep.Past[0].State == PromotionStateDone {
		fmt.Fprintf(t.out, "%s already runs %s\n", stage, short(m.To.SHA))
		return nil
	} else if id, err = t.ask(ctx, stage, asked); err != nil {
		return err
	} else {
		fmt.Fprintf(t.out, "asked for %s on %s\n", short(m.To.SHA), stage)
	}
	if wait.NoWait {
		fmt.Fprintf(t.out, "not waiting; trib status says how it goes\n")
		return nil
	}
	ctx, cancel := wait.context(ctx)
	defer cancel()
	return t.awaitPromotion(ctx, branch, stage, m.To.SHA, id, wait.Interval)
}

// ErrRefused and ErrPromoting end trib promote if its answer isn't yes.
var (
	ErrRefused   = errors.New("it wasn't promoted")
	ErrPromoting = errors.New("still under way; run the same command again to go on waiting")
)

// asked returns the last Ask for a stage, and its ID.
func (t *Trib) asked(stage string) (id string, a Ask, err error) {
	if id, err = t.repo.ref(protocol.Asked + stage); err != nil || id == "" {
		return "", a, err
	}
	return id, a, t.repo.readReport(protocol.Asked+stage, &a)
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
	stage, err := config.Stage(name)
	if err != nil {
		return err
	}
	if stage.Deploy == "" {
		return fmt.Errorf("trib doesn't deploy to %s: its stage in %s names no adapter with deploy", name, cfg.File)
	}
	return nil
}

func (t *Trib) awaitPromotion(ctx context.Context, branch, stage, commit, id string, every time.Duration) error {
	progress := pollProgress{out: t.out}
	for {
		ref, _, err := t.sync(ctx, branch)
		if err == nil {
			var rep PromotionReport
			if rep, err = t.repo.promotions(stage); err == nil {
				p := rep.answer(id)
				switch p.State {
				case "":
					progress.say("waiting for trib watch to pick it up")
				case PromotionStateDeploying:
					progress.say(fmt.Sprint(p))
				case PromotionStateDone:
					s, err := t.stageNow(ref, stage)
					switch {
					case err != nil:
						return err
					case s.State == StageStateFailed:
						fmt.Fprintf(t.out, "%s runs %s, but it fails its checks there; trib explain has the output\n", stage, short(commit))
						if p.From != "" && p.From != commit {
							fmt.Fprintf(t.out, "to go back:\n  trib promote -from %s %s %s\n", short(commit), stage, short(p.From))
						}
						return ErrChecksFailed
					case s.State == StageStatePassed && s.Environment.Running == commit:
						fmt.Fprintf(t.out, "%s runs %s, and it passed there\n", stage, short(commit))
						return nil
					}
					progress.say(fmt.Sprintf("%s runs %s, and trib is checking it", stage, short(commit)))
				case PromotionStateFailed, PromotionStateRefused:
					fallthrough
				default:
					fmt.Fprintln(t.out, p)
					return ErrRefused
				}
			}
		}
		if err != nil && ctx.Err() == nil {
			progress.say(fmt.Sprintf("can't tell how it goes: %v", err))
		}
		pause(ctx, every)
		if ctx.Err() != nil {
			if errors.Is(ctx.Err(), context.DeadlineExceeded) {
				return ErrPromoting
			}
			return ctx.Err()
		}
	}
}

func (t *Trib) stageNow(ref, name string) (*StageSnapshot, error) {
	head, err := t.repo.commit(ref)
	if err != nil {
		return nil, err
	}
	config, err := t.repo.config(head)
	if err != nil {
		return nil, err
	}
	stage, err := config.Stage(name)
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
	s := map[PromotionState]string{
		PromotionStateDeploying: "deploying " + short(p.Commit),
		PromotionStateDone:      "deployed " + short(p.Commit),
		PromotionStateFailed:    "deploying " + short(p.Commit) + " failed",
		PromotionStateRefused:   short(p.Commit) + " was refused",
	}[p.State]
	s += who
	if p.Ended != nil {
		s += ", " + p.Ended.Local().Format("2006-01-02 15:04")
	}
	if p.Why != "" {
		s += ": " + p.Why
	}
	if p.URL != "" && p.State != PromotionStateDone {
		s += "\n  " + p.URL
	}
	return s
}

// promoter carries out what people ask for. It works apart from the rest of Watch, because
// going back can't wait for checks to finish, or until production answers again.
type promoter struct {
	*Trib
	branch string
	page   *pageLink
	said   string // the last problem, so that it is only mentioned once

	told      bool      // the page says that somebody asked for something
	collected time.Time // when it last said what

	strayed map[string]time.Time // when it last looked for strays, by stage
}

// startPromoting does that until ctx is cancelled. The returned function waits for the end.
func (t *Trib) startPromoting(ctx context.Context, branch string, every time.Duration) (wait func()) {
	p := &promoter{Trib: newTrib(t.repo, t.backend, t.out), branch: branch, page: t.page}
	p.events = t.events
	var asked bell // nobody rings it without a page
	if p.page != nil {
		asked = p.page.asked
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		select {
		case <-ctx.Done():
			return
		case <-time.After(every * 2 / 3): // see startHotfixing
		}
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
			case <-asked:
				p.told = true
			case <-time.After(every):
			}
		}
	}()
	return func() { <-done }
}

func (p *promoter) round(ctx context.Context, every time.Duration) error {
	ref := remoteBranchRef(p.branch)
	config, err := p.repo.config(ref)
	if err != nil {
		return err
	}
	if !slices.ContainsFunc(config.Stages, func(s Stage) bool { return s.Deploy != "" }) {
		return nil
	}
	// The rest of Watch fetches too, unless it is busy with something.
	if p.repo.fetchedWithin(2*every) || p.page.quiet() && p.repo.fetchedWithin(catchUp) {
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
			err := p.advance(ctx, config, ref, stage)
			if err == nil {
				err = p.findStrays(ctx, stage)
			}
			if err != nil {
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
		now = Promotion{Ask: asked, ID: id, State: PromotionStateDeploying, Accepted: time.Now().UTC()}
		why, err := p.refuse(config, ref, stage, asked)
		if err != nil {
			return err
		}
		if why != "" {
			now.end(PromotionStateRefused, why)
		} else if len(rep.Past) > 0 && rep.Past[0].Ended == nil {
			rep.Past[0].end(PromotionStateFailed, "somebody asked for "+short(asked.Commit)+" instead")
		}
		if now.Ended == nil {
			rep.Strays = nil // these get something else now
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
	waited := time.Since(now.Accepted)
	switch {
	case err != nil:
		now.Why = err.Error()
		if !now.Started && waited > silentLimit {
			now.end(PromotionStateFailed, now.Why)
		}
	case answer.State == adapter.Failed:
		now.Started, now.URL = true, answer.URL
		now.end(PromotionStateFailed, answer.Why)
	default:
		now.Started, now.URL, now.Why = true, answer.URL, answer.Why
		if answer.State == adapter.Deployed {
			if running, err := running(ctx, stage); err != nil {
				now.Why = err.Error()
			} else if running != now.Commit {
				now.Why = fmt.Sprintf("%s says it is there, but the environment says that it runs %s", stage.Deploy, short(running))
			} else {
				now.end(PromotionStateDone, answer.Why)
			}
		}
	}
	if now.Ended == nil && waited > deployLimit {
		now.end(PromotionStateFailed, strings.TrimSuffix(fmt.Sprintf("it took more than %s: %s", deployLimit, now.Why), ": "))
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

// findStrays asks now and then whether every service still runs what was promoted. It only
// says so if not: somebody may have had a reason.
func (p *promoter) findStrays(ctx context.Context, stage Stage) error {
	if time.Since(p.strayed[stage.Name]) < strayEvery {
		return nil
	}
	rep, err := p.repo.promotions(stage.Name)
	if err != nil {
		return err
	}
	last := slices.IndexFunc(rep.Past, func(o Promotion) bool { return o.State != PromotionStateRefused })
	if last < 0 || rep.Past[last].State != PromotionStateDone {
		return nil
	}
	if p.strayed == nil {
		p.strayed = map[string]time.Time{}
	}
	p.strayed[stage.Name] = time.Now()
	var answer adapter.RunningAnswer
	if err := p.repo.askAdapter(ctx, "trib-deploy-"+stage.Deploy, adapter.RunningRequest{Version: adapter.Version, Ask: "running", Stage: stage.Name}, &answer); err != nil {
		return nil // not every adapter can tell, and a promotion shows what else is wrong
	}
	wants := rep.Past[last].Commit
	var strays []Stray
	for _, s := range answer.Services {
		if s.Commit == wants {
			continue
		}
		stray := Stray{s.Name, s.Commit, wants, time.Now().UTC()}
		if i := slices.IndexFunc(rep.Strays, func(o Stray) bool { return o.Service == s.Name && o.Commit == s.Commit && o.Wants == wants }); i >= 0 {
			stray = rep.Strays[i]
		} else {
			fmt.Fprintf(p.out, "%s: %s\n", stage.Name, stray)
		}
		strays = append(strays, stray)
	}
	if slices.Equal(strays, rep.Strays) {
		return nil
	}
	rep.Strays = strays
	return p.report(ctx, stage, rep)
}

func (p *Promotion) end(state PromotionState, why string) {
	now := time.Now().UTC()
	p.State, p.Why, p.Ended = state, why, &now
}

func (p *promoter) report(ctx context.Context, stage Stage, rep PromotionReport) error {
	data, err := json.Marshal(rep)
	if err != nil {
		return err
	}
	err = p.events.flush(ctx, nil, changing(nil, strings.TrimPrefix(protocol.Done, protocol.Root)+stage.Name, data)...)
	p.page.tell()
	return err
}

// refuse says why something can't be promoted, if it can't. Whoever asked was told the same,
// but anyone who can push could have asked in another way.
func (p *promoter) refuse(config *Config, ref string, stage Stage, a Ask) (string, error) {
	if !isID(a.Commit) {
		return "it doesn't name a commit in full", nil
	}
	if age := time.Since(a.Time); age > AskFresh || age < -AskFresh {
		return "it was asked for at " + a.Time.Local().Format("2006-01-02 15:04") + ", so look again and ask again", nil
	}
	line, err := p.repo.mainline(ref)
	if err != nil {
		return "", err
	}
	before, _ := config.Before(stage)
	passes, err := p.repo.stagePasses(before)
	if err != nil {
		return "", err
	}
	if fix, why, err := p.refuseHotfixes(ref, stage.Name, a.From, a.Commit); err != nil || why != "" {
		return why, err
	} else if !fix {
		if why := passes.refusal(line, before, a.Commit, ref); why != "" {
			return why, nil
		}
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
	base, password string // the page's address has no slash at the end
}

func newPageAsks(page, password string) (*pageAsks, error) {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !Loopback(u.Hostname())) {
		return nil, fmt.Errorf("-page needs an https address, not %q", page)
	}
	if password == "" {
		return nil, fmt.Errorf("-page needs the page's password, in %s", PasswordVariable)
	}
	return &pageAsks{strings.TrimSuffix(page, "/"), password}, nil
}

// pageClient doesn't follow redirects, since it brings the password along.
var pageClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *promoter) collect(ctx context.Context, config *Config) error {
	if p.page == nil || !p.told && p.page.connected() && time.Since(p.collected) < catchUp {
		return nil
	}
	p.told = true // until this works
	req, err := p.page.request(ctx, http.MethodGet, AskedPath)
	if err != nil {
		return err
	}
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
		stage, err := config.Stage(a.Stage)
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
	p.told, p.collected = false, time.Now()
	return nil
}

// AskedPath is where the page has what people decided there.
const AskedPath = "/asked.json"

// PasswordVariable is the environment variable holding the page's password. It isn't
// a flag, because every user of a machine can see its processes' flags.
const PasswordVariable = "TRIB_PASSWORD"

// MetricsTokenVariable grants read-only access to the metrics endpoint.
const MetricsTokenVariable = "TRIB_METRICS_TOKEN"

func Loopback(host string) bool {
	ip := net.ParseIP(host)
	return host == "localhost" || ip != nil && ip.IsLoopback()
}

func (t *Trib) WatchPage(page, password string) error {
	client, err := newPageAsks(page, password)
	if err == nil {
		t.page = newPageLink(client)
	}
	return err
}
