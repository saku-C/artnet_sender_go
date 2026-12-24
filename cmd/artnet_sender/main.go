package main

import (
	"context"
	"flag"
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

	"github.com/saku-C/artnet_sender_go/internal/artnet"
	"github.com/saku-C/artnet_sender_go/internal/state"
	"github.com/saku-C/artnet_sender_go/internal/version"
	"github.com/saku-C/artnet_sender_go/internal/web"
)

func main() {
	defaultAddr := ":8080"
	addrFlag := flag.String("addr", defaultAddr, "HTTP listen address (e.g. :8080 or 127.0.0.1:8080)")
	ipFlag := flag.String("ip", "", "Initial Art-Net target IPv4 address (default 127.0.0.1)")
	stateFlag := flag.String("state", "", "Path to a JSON state file to import on startup")
	noBrowser := flag.Bool("no-browser", false, "Do not open the web browser automatically on startup")
	autoExit := flag.Bool("auto-exit", true, "Automatically exit when all browser tabs are closed (disabled with -no-browser unless explicitly set)")
	exitGrace := flag.Duration("exit-grace", 5*time.Second, "Grace period before auto-exit after the last browser tab closes")
	showVersion := flag.Bool("version", false, "Print version and exit")
	flag.Parse()

	if *showVersion {
		fmt.Printf("artnet_sender_go v%s\n", version.Version)
		return
	}

	sender, err := artnet.NewSender()
	if err != nil {
		log.Fatalf("Failed to initialize Art-Net sender: %v", err)
	}
	defer sender.Stop()

	manager := state.NewManager(sender)

	if *stateFlag != "" {
		raw, err := os.ReadFile(*stateFlag)
		if err != nil {
			log.Fatalf("Failed to read state file %q: %v", *stateFlag, err)
		}
		if _, err := manager.ImportJSON(raw); err != nil {
			log.Fatalf("Failed to import state file %q: %v", *stateFlag, err)
		}
	}

	if *ipFlag != "" {
		if _, err := manager.SetTargetIP(*ipFlag); err != nil {
			log.Fatalf("Invalid -ip %q: %v", *ipFlag, err)
		}
	}

	listener, actualAddr, port, err := listenWithFallback(*addrFlag, !isFlagPassed("addr"))
	if err != nil {
		log.Fatalf("Failed to bind HTTP server: %v", err)
	}

	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()

	enableAutoExit := *autoExit
	if *noBrowser && !isFlagPassed("auto-exit") {
		enableAutoExit = false
	}

	srv, err := web.NewServer(manager, web.Options{
		ListenAddr:   actualAddr,
		ListenPort:   port,
		OnShutdown:   stop,
		ShutdownCtx:  ctx,
		AllowSelfUpd: isBuiltExecutable(),
		AutoExit:     enableAutoExit,
		ExitGrace:    *exitGrace,
	})
	if err != nil {
		log.Fatalf("Failed to initialize web server: %v", err)
	}

	httpServer := &http.Server{
		Handler:           srv.Handler(),
		ReadHeaderTimeout: 10 * time.Second,
	}

	localURL := fmt.Sprintf("http://127.0.0.1:%d", port)
	fmt.Printf("artnet_sender_go v%s\n", version.Version)
	fmt.Printf("Local UI : %s\n", localURL)
	if !isLoopbackBind(*addrFlag) {
		for _, lanURL := range web.DiscoverLANURLs(port) {
			fmt.Printf("Mobile UI: %s\n", lanURL)
		}
	}
	fmt.Printf("Art-Net  : UDP port %d (40Hz)\n", artnet.Port)
	fmt.Println("Press Ctrl+C to stop.")

	errCh := make(chan error, 1)
	go func() {
		if err := httpServer.Serve(listener); err != nil && err != http.ErrServerClosed {
			errCh <- err
		}
		close(errCh)
	}()

	if !*noBrowser {
		go func() {
			time.Sleep(250 * time.Millisecond)
			openBrowser(localURL)
		}()
	}

	select {
	case <-ctx.Done():
	case err := <-errCh:
		if err != nil {
			log.Printf("HTTP server error: %v", err)
		}
	}

	shutdownCtx, cancel := context.WithTimeout(context.Background(), 3*time.Second)
	defer cancel()
	_ = httpServer.Shutdown(shutdownCtx)
	sender.Stop()
}

func listenWithFallback(addr string, allowFallback bool) (net.Listener, string, int, error) {
	ln, err := net.Listen("tcp", addr)
	if err != nil && allowFallback {
		ln, err = net.Listen("tcp", ":0")
	}
	if err != nil {
		return nil, "", 0, err
	}
	tcpAddr, ok := ln.Addr().(*net.TCPAddr)
	if !ok {
		_ = ln.Close()
		return nil, "", 0, fmt.Errorf("unexpected listener address type: %T", ln.Addr())
	}
	return ln, ln.Addr().String(), tcpAddr.Port, nil
}

func isFlagPassed(name string) bool {
	found := false
	flag.Visit(func(f *flag.Flag) {
		if f.Name == name {
			found = true
		}
	})
	return found
}

func isLoopbackBind(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return false
	}
	return host == "127.0.0.1" || host == "localhost" || host == "::1"
}

func isBuiltExecutable() bool {
	exe, err := os.Executable()
	if err != nil {
		return false
	}
	clean := strings.ToLower(filepath.Clean(exe))
	tmpDir := strings.ToLower(filepath.Clean(os.TempDir()))
	// `go run` executes binaries inside the OS temp directory (`go-build*`).
	return !strings.HasPrefix(clean, tmpDir)
}

func openBrowser(url string) {
	var cmd *exec.Cmd
	switch runtime.GOOS {
	case "windows":
		cmd = exec.Command("rundll32", "url.dll,FileProtocolHandler", url)
	case "darwin":
		cmd = exec.Command("open", url)
	default:
		cmd = exec.Command("xdg-open", url)
	}
	_ = cmd.Start()
}
