package engine

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"github.com/jonnii/trib/internal/httpx"
)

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

// pageAddress leaves out the slash at the end. What goes to another machine has to be secret
// on the way.
func pageAddress(page string) (string, error) {
	u, err := url.Parse(page)
	if err != nil || u.Host == "" || u.Scheme != "https" && (u.Scheme != "http" || !httpx.Loopback(u.Hostname())) {
		return "", fmt.Errorf("needs an https address, not %q", page)
	}
	return strings.TrimSuffix(page, "/"), nil
}

func newPageAsks(page, password string) (*pageAsks, error) {
	address, err := pageAddress(page)
	if err != nil {
		return nil, fmt.Errorf("-page %w", err)
	}
	if password == "" {
		return nil, fmt.Errorf("-page needs the page's password, in %s", PasswordVariable)
	}
	return &pageAsks{address, password}, nil
}

// pageClient doesn't follow redirects, since it brings the password along.
var pageClient = &http.Client{Timeout: 10 * time.Second, CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}

func (p *pageAsks) request(ctx context.Context, method, path string) (*http.Request, error) {
	req, err := http.NewRequestWithContext(ctx, method, p.base+path, nil)
	if err == nil {
		req.SetBasicAuth("trib-watch", p.password)
	}
	return req, err
}

func (p *pageAsks) stageAsks(ctx context.Context) (asks []StageAsk, err error) {
	_, err = p.get(ctx, AskedPath, &asks)
	return asks, err
}

// muteAsks returns nothing if the page is older than that.
func (p *pageAsks) muteAsks(ctx context.Context) (asks []MuteAsk, err error) {
	if code, err := p.get(ctx, AskedMutesPath, &asks); err != nil && code != http.StatusNotFound {
		return nil, err
	}
	return asks, nil
}

// get reads what the page has at a path. It also returns the status code, if there was one.
func (p *pageAsks) get(ctx context.Context, path string, into any) (code int, err error) {
	req, err := p.request(ctx, http.MethodGet, path)
	if err != nil {
		return 0, err
	}
	res, err := pageClient.Do(req)
	if err != nil {
		return 0, fmt.Errorf("asking the page: %w", err)
	}
	defer res.Body.Close()
	if res.StatusCode != http.StatusOK {
		return res.StatusCode, fmt.Errorf("asking the page: it answered %s", res.Status)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 64<<10)).Decode(into); err != nil {
		return res.StatusCode, fmt.Errorf("asking the page: %w", err)
	}
	return res.StatusCode, nil
}

// AskedPath is where the page has what people decided there, and AskedMutesPath the same about
// tests.
const (
	AskedPath      = "/asked.json"
	AskedMutesPath = "/asked-mutes.json"
)

// PasswordVariable is the environment variable holding the page's password. It isn't
// a flag, because every user of a machine can see its processes' flags.
const PasswordVariable = "TRIB_PASSWORD"

// MetricsTokenVariable grants read-only access to the metrics endpoint.
const MetricsTokenVariable = "TRIB_METRICS_TOKEN"

func (t *Trib) WatchPage(page, password string) error {
	client, err := newPageAsks(page, password)
	if err == nil {
		t.page = newPageLink(client)
		t.tapes = t.page.tapes
	}
	return err
}
