// Command trib-traces-otlp turns trib's events into traces of what landed, for anything that
// takes OpenTelemetry's protocol, such as its Collector or Jaeger:
//
//	trib events -follow -json -n 5000 | trib-traces-otlp -new
//
// It is set up with OpenTelemetry's own variables, such as OTEL_EXPORTER_OTLP_ENDPOINT.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"
)

const (
	mostAtOnce = 50          // how many traces go into one request
	quiet      = time.Second // how long there has to be no news before it sends what it has
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "trib-traces-otlp:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, in io.Reader, said io.Writer) error {
	flags := flag.NewFlagSet("trib-traces-otlp", flag.ContinueOnError)
	flags.SetOutput(said)
	onlyNew := flags.Bool("new", false, "leave out what ended before this started")
	page := flags.String("page", "", "the address of trib's page, to link to it")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() > 0 {
		return fmt.Errorf("unexpected argument %q; it reads the events from trib events -json", flags.Arg(0))
	}
	to, err := newExporter(os.Getenv, *page)
	if err != nil {
		return err
	}
	var since time.Time
	if *onlyNew {
		since = time.Now()
	}

	events, broken := make(chan event), make(chan error, 1)
	go func() {
		defer close(events)
		decoder := json.NewDecoder(in)
		for {
			var e event
			if err := decoder.Decode(&e); err != nil {
				if !errors.Is(err, io.EOF) {
					broken <- fmt.Errorf("reading events: %w", err)
				}
				return
			}
			select {
			case events <- e:
			case <-ctx.Done():
				return
			}
		}
	}()

	seen := newTracer()
	var done []trace
	var failed error
	send := func() {
		// Whoever follows events for weeks wants the next traces, even if these are lost.
		if err := to.send(ctx, done); err != nil {
			failed = fmt.Errorf("%d traces weren't sent: %w", len(done), err)
			fmt.Fprintln(said, "trib-traces-otlp:", failed)
		}
		done = nil
	}
	for {
		var idle <-chan time.Time
		if len(done) > 0 {
			idle = time.After(quiet)
		}
		select {
		case <-ctx.Done():
			return nil
		case <-idle:
			send()
		case e, ok := <-events:
			if !ok {
				send()
				select {
				case err := <-broken:
					return err
				default:
					return failed
				}
			}
			if t, ended := seen.take(e); ended && !t.root.end.Before(since) {
				if done = append(done, t); len(done) == mostAtOnce {
					send()
				}
			}
		}
	}
}
