package main

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/ajmerr/wirehaven/internal/archinstall"
	"github.com/ajmerr/wirehaven/internal/plan"
)

func install(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("install", flag.ExitOnError)
	server := fs.String("server", "", "WireHaven server URL")
	fs.Parse(args)
	if *server == "" {
		return errors.New("--server is required")
	}
	id, token, err := deploymentFromCmdline()
	if err != nil {
		return err
	}
	c := &deployClient{
		url:   fmt.Sprintf("%s/api/v1/deployments/%d", strings.TrimSuffix(*server, "/"), id),
		token: token,
		http:  &http.Client{Timeout: 30 * time.Second},
	}
	p, err := c.plan(ctx)
	if err != nil {
		return fmt.Errorf("fetch install plan: %w", err)
	}

	r := newReporter(c)
	switch p.OS {
	case plan.OSArch:
		err = archinstall.Run(ctx, p, r)
	default:
		err = fmt.Errorf("unsupported OS %q", p.OS)
	}
	r.finish(ctx, err)
	if err != nil {
		fmt.Printf("\nThe install failed: %v\nThis machine stays in the live environment so the failure can be inspected.\n\n", err)
		return err
	}
	fmt.Printf("\nInstalled %s. Rebooting.\n\n", p.Hostname)
	return exec.Command("systemctl", "reboot").Run()
}

// deploymentFromCmdline reads the deployment the boot menu started, passed as
// wirehaven.deployment=ID wirehaven.token=TOKEN.
func deploymentFromCmdline() (int64, string, error) {
	cmdline, err := os.ReadFile("/proc/cmdline")
	if err != nil {
		return 0, "", err
	}
	var id int64
	var token string
	for arg := range strings.FieldsSeq(string(cmdline)) {
		if v, ok := strings.CutPrefix(arg, "wirehaven.deployment="); ok {
			id, _ = strconv.ParseInt(v, 10, 64)
		}
		if v, ok := strings.CutPrefix(arg, "wirehaven.token="); ok {
			token = v
		}
	}
	if id == 0 || token == "" {
		return 0, "", errors.New("no deployment on the kernel command line; boot from WireHaven's install menu")
	}
	return id, token, nil
}

type deployClient struct {
	url   string
	token string
	http  *http.Client
}

func (c *deployClient) plan(ctx context.Context) (plan.Plan, error) {
	var p plan.Plan
	resp, err := c.do(ctx, http.MethodGet, "/plan", nil)
	if err != nil {
		return p, err
	}
	defer resp.Body.Close()
	return p, json.NewDecoder(resp.Body).Decode(&p)
}

func (c *deployClient) report(ctx context.Context, e plan.Event) error {
	body, err := json.Marshal(e)
	if err != nil {
		return err
	}
	resp, err := c.do(ctx, http.MethodPost, "/events", body)
	if err != nil {
		return err
	}
	return resp.Body.Close()
}

func (c *deployClient) do(ctx context.Context, method, path string, body []byte) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, method, c.url+path, bytes.NewReader(body))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Authorization", "Bearer "+c.token)
	req.Header.Set("Content-Type", "application/json")
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode >= 300 {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		resp.Body.Close()
		return nil, fmt.Errorf("%s: %s", resp.Status, bytes.TrimSpace(msg))
	}
	return resp, nil
}

// reporter shows install output on the console and sends it to the server in batches.
type reporter struct {
	client *deployClient

	mu      sync.Mutex
	partial []byte
	lines   []string

	// sending keeps batches and step changes in order.
	sending sync.Mutex
	stop    chan struct{}
	stopped chan struct{}
}

func newReporter(c *deployClient) *reporter {
	r := &reporter{client: c, stop: make(chan struct{}), stopped: make(chan struct{})}
	go r.flushEverySecond()
	return r
}

func (r *reporter) Write(p []byte) (int, error) {
	os.Stdout.Write(p)
	r.mu.Lock()
	defer r.mu.Unlock()
	r.partial = append(r.partial, p...)
	for {
		i := bytes.IndexAny(r.partial, "\r\n")
		if i < 0 {
			break
		}
		if i > 0 {
			r.lines = append(r.lines, string(r.partial[:i]))
		}
		r.partial = r.partial[i+1:]
	}
	return len(p), nil
}

func (r *reporter) Step(name string) {
	fmt.Printf("\n==> %s\n", name)
	r.send(context.Background(), plan.Event{Step: name})
}

func (r *reporter) flushEverySecond() {
	defer close(r.stopped)
	tick := time.NewTicker(time.Second)
	defer tick.Stop()
	for {
		select {
		case <-r.stop:
			return
		case <-tick.C:
			r.send(context.Background(), plan.Event{})
		}
	}
}

// send attaches the pending output to e. Output that can't be delivered is dropped; the
// console still has it.
func (r *reporter) send(ctx context.Context, e plan.Event) error {
	r.sending.Lock()
	defer r.sending.Unlock()
	r.mu.Lock()
	e.Lines, r.lines = r.lines, nil
	r.mu.Unlock()
	if e.Step == "" && e.State == "" && len(e.Lines) == 0 {
		return nil
	}
	err := r.client.report(ctx, e)
	if err != nil {
		fmt.Fprintf(os.Stderr, "wirehaven-agent: report progress: %v\n", err)
	}
	return err
}

// finish reports the outcome, retrying because the server must not be left thinking the
// install is still running.
func (r *reporter) finish(ctx context.Context, installErr error) {
	close(r.stop)
	<-r.stopped
	r.mu.Lock()
	if len(r.partial) > 0 {
		r.lines = append(r.lines, string(r.partial))
		r.partial = nil
	}
	r.mu.Unlock()

	e := plan.Event{State: plan.StateSucceeded}
	if installErr != nil {
		e = plan.Event{State: plan.StateFailed, Error: installErr.Error()}
	}
	for attempt := 1; attempt <= 10; attempt++ {
		if r.send(ctx, e) == nil {
			return
		}
		time.Sleep(3 * time.Second)
	}
}
