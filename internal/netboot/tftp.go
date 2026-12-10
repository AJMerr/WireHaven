package netboot

import (
	"bytes"
	"context"
	"io"
	"log/slog"
	"os"
	"strings"
	"time"

	"github.com/pin/tftp/v3"
)

// ServeTFTP serves the iPXE binary, the only file firmware fetches before iPXE takes over with HTTP.
func ServeTFTP(ctx context.Context, addr, ipxePath string) error {
	ipxe, err := os.ReadFile(ipxePath)
	if err != nil {
		return err
	}
	srv := tftp.NewServer(func(name string, rf io.ReaderFrom) error {
		if strings.TrimPrefix(name, "/") != ipxeBinary {
			return os.ErrNotExist
		}
		_, err := rf.ReadFrom(bytes.NewReader(ipxe))
		return err
	}, nil)
	srv.SetTimeout(5 * time.Second)

	go func() {
		<-ctx.Done()
		srv.Shutdown()
	}()
	slog.Info("TFTP listening", "addr", addr)
	if err := srv.ListenAndServe(addr); err != nil && ctx.Err() == nil {
		return err
	}
	return nil
}
