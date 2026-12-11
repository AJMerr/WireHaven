// Command wirehaven is the WireHaven server.
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"

	"golang.org/x/sync/errgroup"

	"github.com/ajmerr/wirehaven/internal/buildinfo"
	"github.com/ajmerr/wirehaven/internal/db"
	"github.com/ajmerr/wirehaven/internal/deploy"
	"github.com/ajmerr/wirehaven/internal/events"
	"github.com/ajmerr/wirehaven/internal/inventory"
	"github.com/ajmerr/wirehaven/internal/liveimage"
	"github.com/ajmerr/wirehaven/internal/netboot"
	"github.com/ajmerr/wirehaven/internal/pkgcache"
	"github.com/ajmerr/wirehaven/web"
)

type config struct {
	netbootInterface string
	bootPort         int
	adminListen      string
	databaseURL      string
	dataDir          string
	ipxeEFI          string
	agentBinary      string
	archMirror       string
	archRelease      string
}

func main() {
	var c config
	flag.StringVar(&c.netbootInterface, "netboot-interface", os.Getenv("WIREHAVEN_NETBOOT_INTERFACE"), "LAN interface to answer PXE clients on")
	flag.IntVar(&c.bootPort, "boot-port", 8081, "HTTP port hosts on the LAN use for boot files and registration")
	flag.StringVar(&c.adminListen, "admin-listen", envOr("WIREHAVEN_ADMIN_LISTEN", "127.0.0.1:8080"), "admin UI address, host:port or unix:/path")
	flag.StringVar(&c.databaseURL, "database-url", os.Getenv("WIREHAVEN_DATABASE_URL"), "Postgres connection string")
	flag.StringVar(&c.dataDir, "data-dir", envOr("WIREHAVEN_DATA_DIR", "/var/lib/wirehaven"), "directory for cached images")
	flag.StringVar(&c.ipxeEFI, "ipxe-efi", os.Getenv("WIREHAVEN_IPXE_EFI"), "path to the x86-64 UEFI iPXE binary")
	flag.StringVar(&c.agentBinary, "agent-binary", "", "path to wirehaven-agent (default: next to this executable)")
	flag.StringVar(&c.archMirror, "arch-mirror", "https://geo.mirror.pkgbuild.com", "Arch mirror base URL, for packages and the live image")
	flag.StringVar(&c.archRelease, "arch-release", "latest", "Arch live image release, e.g. 2026.12.01")
	showVersion := flag.Bool("version", false, "print the version and exit")
	flag.Parse()
	if *showVersion {
		fmt.Println(buildinfo.Version())
		return
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, c); err != nil {
		slog.Error("wirehaven stopped", "err", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, c config) error {
	if c.netbootInterface == "" || c.databaseURL == "" || c.ipxeEFI == "" {
		return errors.New("--netboot-interface, --database-url and --ipxe-efi are required")
	}
	slog.Info("starting WireHaven", "version", buildinfo.Version())
	if c.agentBinary == "" {
		exe, err := os.Executable()
		if err != nil {
			return err
		}
		c.agentBinary = filepath.Join(filepath.Dir(exe), "wirehaven-agent")
	}
	if _, err := os.Stat(c.agentBinary); err != nil {
		return fmt.Errorf("agent binary: %w", err)
	}
	ip, err := interfaceIPv4(c.netbootInterface)
	if err != nil {
		return err
	}

	pool, err := db.Open(ctx, c.databaseURL)
	if err != nil {
		return fmt.Errorf("database: %w", err)
	}
	defer pool.Close()

	broker := events.NewBroker()
	inv := inventory.New(pool, broker)
	archMirror := strings.TrimSuffix(c.archMirror, "/")
	live := liveimage.New(filepath.Join(c.dataDir, "live"), archMirror+"/iso")
	packages := pkgcache.New(filepath.Join(c.dataDir, "cache", "archlinux"), archMirror, pkgcache.Pacman)
	lanAddr := net.JoinHostPort(ip.String(), strconv.Itoa(c.bootPort))
	baseURL := "http://" + lanAddr
	deployments := deploy.New(pool, inv, broker, []string{
		baseURL + "/mirror/archlinux/$repo/os/$arch",
		archMirror + "/$repo/os/$arch",
	})

	lan := http.NewServeMux()
	(&netboot.Boot{BaseURL: baseURL, Hosts: inv, Deployments: deployments, Live: live}).Register(lan)
	lan.HandleFunc("POST /api/v1/register", inv.HandleRegister)
	lan.Handle("GET /mirror/archlinux/{path...}", packages)
	lan.HandleFunc("GET /api/v1/deployments/{id}/plan", deployments.HandlePlan)
	lan.HandleFunc("POST /api/v1/deployments/{id}/events", deployments.HandleEvent)
	lan.HandleFunc("GET /dl/wirehaven-agent", func(w http.ResponseWriter, r *http.Request) {
		http.ServeFile(w, r, c.agentBinary)
	})

	admin := http.NewServeMux()
	admin.HandleFunc("GET /api/v1/hosts", inv.HandleList)
	admin.Handle("GET /api/v1/events", broker)
	admin.HandleFunc("GET /api/v1/deployments", deployments.HandleLatest)
	admin.HandleFunc("POST /api/v1/hosts/{id}/deployments", deployments.HandleQueue)
	admin.HandleFunc("POST /api/v1/deployments/{id}/cancel", deployments.HandleCancel)
	admin.HandleFunc("GET /api/v1/deployments/{id}/log", deployments.HandleLog)
	admin.Handle("GET /", web.Handler())

	g, ctx := errgroup.WithContext(ctx)
	g.Go(func() error {
		for {
			err := live.Sync(ctx, c.archRelease)
			if err == nil || ctx.Err() != nil {
				return nil
			}
			slog.Error("sync Arch live image, retrying in 1m", "err", err)
			select {
			case <-ctx.Done():
				return nil
			case <-time.After(time.Minute):
			}
		}
	})
	g.Go(func() error {
		return (&netboot.ProxyDHCP{Interface: c.netbootInterface, IP: ip, ScriptURL: baseURL + "/boot.ipxe"}).Serve(ctx)
	})
	g.Go(func() error { return netboot.ServeTFTP(ctx, net.JoinHostPort(ip.String(), "69"), c.ipxeEFI) })
	g.Go(func() error { return serveHTTP(ctx, "LAN", "tcp", lanAddr, lan) })
	g.Go(func() error {
		network, addr := "tcp", c.adminListen
		if path, ok := strings.CutPrefix(addr, "unix:"); ok {
			network, addr = "unix", path
			os.Remove(path)
		}
		return serveHTTP(ctx, "admin", network, addr, guardAdmin(c.adminListen, admin))
	})
	return g.Wait()
}

func serveHTTP(ctx context.Context, name, network, addr string, h http.Handler) error {
	ln, err := net.Listen(network, addr)
	if err != nil {
		return err
	}
	srv := &http.Server{Handler: h, ReadHeaderTimeout: 10 * time.Second}
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		srv.Shutdown(shutdown)
	}()
	slog.Info("HTTP listening", "server", name, "addr", ln.Addr())
	if err := srv.Serve(ln); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func interfaceIPv4(name string) (net.IP, error) {
	iface, err := net.InterfaceByName(name)
	if err != nil {
		return nil, err
	}
	addrs, err := iface.Addrs()
	if err != nil {
		return nil, err
	}
	for _, a := range addrs {
		if n, ok := a.(*net.IPNet); ok && n.IP.To4() != nil {
			return n.IP.To4(), nil
		}
	}
	return nil, fmt.Errorf("%s has no IPv4 address", name)
}

func envOr(key, fallback string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return fallback
}

// guardAdmin rejects cross-origin writes, so another site open in the admin's browser can't
// queue an install. On a loopback listener it also rejects other host names, which is how
// DNS rebinding reaches a localhost-only service.
func guardAdmin(listen string, h http.Handler) http.Handler {
	h = http.NewCrossOriginProtection().Handler(h)
	host, _, err := net.SplitHostPort(listen)
	if err != nil || !isLoopback(host) {
		return h
	}
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		name, _, err := net.SplitHostPort(r.Host)
		if err != nil {
			name = r.Host
		}
		if !isLoopback(name) {
			http.Error(w, "this address only answers to localhost", http.StatusMisdirectedRequest)
			return
		}
		h.ServeHTTP(w, r)
	})
}

func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}
	ip := net.ParseIP(host)
	return ip != nil && ip.IsLoopback()
}
