// Command wirehaven-agent runs on WireHaven hosts and reports to the WireHaven server.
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
	"os/signal"
	"strings"
	"time"

	"github.com/ajmerr/wirehaven/internal/buildinfo"
	"github.com/ajmerr/wirehaven/internal/facts"
)

func main() {
	if len(os.Args) < 2 {
		fmt.Fprintln(os.Stderr, "usage: wirehaven-agent register|install --server URL | version")
		os.Exit(2)
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt)
	defer stop()

	var err error
	switch os.Args[1] {
	case "register":
		err = register(ctx, os.Args[2:])
	case "install":
		err = install(ctx, os.Args[2:])
	case "version":
		fmt.Println(buildinfo.Version())
	default:
		err = fmt.Errorf("unknown command %q", os.Args[1])
	}
	if err != nil {
		fmt.Fprintln(os.Stderr, "wirehaven-agent:", err)
		os.Exit(1)
	}
}

func register(ctx context.Context, args []string) error {
	fs := flag.NewFlagSet("register", flag.ExitOnError)
	server := fs.String("server", "", "WireHaven server URL")
	fs.Parse(args)
	if *server == "" {
		return errors.New("--server is required")
	}

	host, err := facts.Collect()
	if err != nil {
		return err
	}
	body, err := json.Marshal(host)
	if err != nil {
		return err
	}

	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, strings.TrimSuffix(*server, "/")+"/api/v1/register", bytes.NewReader(body))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		msg, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		return fmt.Errorf("server rejected registration: %s: %s", resp.Status, bytes.TrimSpace(msg))
	}

	fmt.Printf("\nRegistered with WireHaven as %s.\nThis machine is now an unprovisioned host. Reboot or power off to leave the live environment.\n\n", host.BootMAC)
	return nil
}
