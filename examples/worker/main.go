// Command worker is the smallest worker app worth deploying on the platform:
// a program with no website, like a Discord bot. It runs until it's stopped,
// logging a heartbeat, so a deploy can be checked end to end without a URL.
//
// It keeps one file in its data folder (DATA_DIR, default /data): how many
// times it has started. Each start adds one and logs "run N", so the count
// carrying on across deploys shows the platform's data volume keeping its
// files. It can also be made to crash on purpose (CRASH=1), to show a deploy
// that fails and gives way to the previous version.
package main

import (
	"context"
	"errors"
	"fmt"
	"io/fs"
	"log/slog"
	"os"
	"os/signal"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
)

func main() {
	dir := os.Getenv("DATA_DIR")
	if dir == "" {
		dir = "/data"
	}
	n, err := countStart(filepath.Join(dir, "count"))
	if err != nil {
		slog.Error("counting this start", "err", err)
		os.Exit(1)
	}
	slog.Info(fmt.Sprintf("run %d", n))

	if os.Getenv("CRASH") == "1" {
		// Long enough to be seen starting, well inside the platform's
		// 15-second check.
		time.Sleep(3 * time.Second)
		slog.Error("crashing on purpose (CRASH=1)")
		os.Exit(1)
	}

	// Runs until the platform stops it: SIGTERM (passed on by Docker's init).
	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGTERM, os.Interrupt)
	defer stop()
	tick := time.NewTicker(30 * time.Second)
	defer tick.Stop()
	for {
		select {
		case <-ctx.Done():
			slog.Info("stopping")
			return
		case <-tick.C:
			slog.Info("still running")
		}
	}
}

// countStart adds one to the count in path (0 if it doesn't exist yet) and
// returns the new count. Written to a temporary file and renamed over the
// old one, so a crash mid-write can't leave a half-written count.
func countStart(path string) (int, error) {
	n := 0
	b, err := os.ReadFile(path)
	switch {
	case err == nil:
		if n, err = strconv.Atoi(strings.TrimSpace(string(b))); err != nil {
			return 0, fmt.Errorf("reading %s: %w", path, err)
		}
	case !errors.Is(err, fs.ErrNotExist):
		return 0, err
	}
	n++
	tmp := path + ".tmp"
	if err := os.WriteFile(tmp, []byte(strconv.Itoa(n)+"\n"), 0o644); err != nil {
		return 0, err
	}
	return n, os.Rename(tmp, path)
}
