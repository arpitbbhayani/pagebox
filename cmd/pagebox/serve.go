package main

import (
	"context"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/exec"
	"os/signal"
	"path/filepath"
	"runtime"
	"strings"
	"syscall"
	"time"

	"github.com/spf13/cobra"

	pbconfig "github.com/arpitbhayani/pagebox/internal/config"
	"github.com/arpitbhayani/pagebox/internal/index"
	"github.com/arpitbhayani/pagebox/internal/server"
	"github.com/arpitbhayani/pagebox/internal/ui"
)

var servePort int
var serveNoOpen bool

func init() {
	serveCmd.Flags().IntVarP(&servePort, "port", "p", 8732, "port to serve on")
	serveCmd.Flags().BoolVar(&serveNoOpen, "no-open", false, "do not automatically open the page in the browser")
}

var serveCmd = &cobra.Command{
	Use:   "serve <page>",
	Short: "Serve a single page over HTTP in the foreground",
	Long: `Starts a foreground HTTP server that renders and serves the single document specified in <page>.
<page> may be a local file path (e.g. ./notes.md, /path/to/doc.html) or a document ID/path in your configured docs directory.`,
	Args: cobra.ExactArgs(1),
	Run: func(cmd *cobra.Command, args []string) {
		cfg, err := pbconfig.Load()
		if err != nil {
			cfg = pbconfig.DefaultConfig()
		}

		idx, _ := index.NewStore()
		filePath, docID, err := resolveServeTarget(args[0], cfg, idx)
		if err != nil {
			ui.PrintErr("cannot serve page", err.Error(), nil)
			os.Exit(1)
		}

		srv := server.NewSinglePage(filePath, docID)

		port := cfg.Port
		if port <= 0 {
			port = 8732
		}
		if cmd.Flags().Changed("port") {
			port = servePort
		}
		bind := cfg.Bind
		if bind == "" {
			bind = "127.0.0.1"
		}

		addr := fmt.Sprintf("%s:%d", bind, port)
		ln, err := net.Listen("tcp", addr)
		if err != nil && port == 80 && strings.Contains(err.Error(), "permission denied") {
			port = 8732
			addr = fmt.Sprintf("%s:%d", bind, port)
			ln, err = net.Listen("tcp", addr)
			if err == nil {
				ui.PrintWarn("port 80 requires elevated privileges", fmt.Sprintf("falling back to http://localhost:%d", port), nil)
			}
		}
		if err != nil {
			ui.PrintErr(fmt.Sprintf("failed to bind to %s", addr), err.Error(), nil)
			os.Exit(1)
		}

		httpServer := &http.Server{
			Addr:    addr,
			Handler: srv,
		}

		displayAddr := fmt.Sprintf("http://localhost:%d", port)
		if port == 80 {
			displayAddr = "http://localhost"
		}

		ui.Heading("pagebox serve", nil, os.Stdout)
		ui.KV("page", filePath, 10, os.Stdout)
		ui.KV("address", displayAddr, 10, os.Stdout)
		ui.Rule(os.Stdout)
		ui.PrintOk(fmt.Sprintf("serving %s on %s", docID, displayAddr), "", nil)
		ui.PrintInfo("running in foreground", "Press Ctrl+C to stop", nil)

		go func() {
			if err := httpServer.Serve(ln); err != nil && err != http.ErrServerClosed {
				log.Fatalf("server error: %v", err)
			}
		}()

		if !serveNoOpen {
			if err := openBrowser(displayAddr); err != nil {
				ui.PrintWarn("could not open browser automatically", err.Error(), nil)
			}
		}

		c := make(chan os.Signal, 1)
		signal.Notify(c, os.Interrupt, syscall.SIGTERM)
		<-c

		shutdownCtx, shutdownCancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer shutdownCancel()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			log.Printf("server shutdown error: %v", err)
		}
		ui.PrintOk("stopped", "", nil)
	},
}

// resolveServeTarget resolves a CLI argument to an absolute file path and a display document ID.
func resolveServeTarget(rawArg string, cfg pbconfig.Config, idx *index.Store) (string, string, error) {
	arg := expandHome(strings.TrimSpace(rawArg))
	if arg == "" {
		return "", "", fmt.Errorf("page argument is empty")
	}

	// 1. Direct path on disk (absolute or relative to cwd)
	if fi, err := os.Stat(arg); err == nil {
		if fi.IsDir() {
			return "", "", fmt.Errorf("%q is a directory; pass a single page file", rawArg)
		}
		abs, err := filepath.Abs(arg)
		if err != nil {
			abs = arg
		}
		id := index.TrimDocExt(filepath.Base(abs))
		if cfg.DocsDir != "" {
			if rel, err := filepath.Rel(cfg.DocsDir, abs); err == nil && !strings.HasPrefix(rel, "..") && rel != "." {
				id = index.TrimDocExt(filepath.ToSlash(rel))
			}
		}
		return abs, id, nil
	}

	// 2. Lookup by document ID / key in index
	if idx != nil {
		if entry, ok := idx.Get(arg); ok && entry.Key != "" && cfg.DocsDir != "" {
			p := filepath.Join(cfg.DocsDir, filepath.FromSlash(entry.Key))
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				return p, entry.ID, nil
			}
		}
	}

	// 3. Lookup inside cfg.DocsDir with or without known extensions
	if cfg.DocsDir != "" {
		candidates := []string{
			arg,
			arg + ".html",
			arg + ".md",
			arg + ".markdown",
		}
		for _, cand := range candidates {
			p := filepath.Join(cfg.DocsDir, filepath.FromSlash(cand))
			if fi, err := os.Stat(p); err == nil && !fi.IsDir() {
				rel, err := filepath.Rel(cfg.DocsDir, p)
				id := index.TrimDocExt(filepath.Base(p))
				if err == nil {
					id = index.TrimDocExt(filepath.ToSlash(rel))
				}
				return p, id, nil
			}
		}
	}

	return "", "", fmt.Errorf("page %q not found", rawArg)
}

func browserCommand(goos, url string) (string, []string) {
	switch goos {
	case "darwin":
		return "open", []string{url}
	case "windows":
		return "rundll32", []string{"url.dll,FileProtocolHandler", url}
	default:
		if _, err := exec.LookPath("wslview"); err == nil {
			return "wslview", []string{url}
		}
		return "xdg-open", []string{url}
	}
}

func openBrowser(url string) error {
	name, args := browserCommand(runtime.GOOS, url)
	return exec.Command(name, args...).Start()
}
