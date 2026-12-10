package main

import (
	"context"
	"flag"
	"fmt"
	"log"
	"net"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	tosapp "github.com/LuYifei2011/tos-app-kit/go"
	nasfiles "github.com/LuYifei2011/tos-app-kit/go/files"
	appconfig "tos-checksum-tool"
)

func main() {
	if err := run(); err != nil {
		log.Fatal(err)
	}
}

func run() error {
	config := appconfig.Load()
	dev := flag.Bool("dev", false, "use loopback development mode without TOS login")
	listen := flag.String("listen", "127.0.0.1:18947", "development listener")
	web := flag.String("web", "dist", "development static web directory")
	devRoot := flag.String("files-root", "", "explicit local development file root (requires --dev)")
	flag.Parse()
	if *devRoot != "" {
		if !*dev {
			return fmt.Errorf("--files-root requires --dev")
		}
		resolved, err := filepath.EvalSymlinks(*devRoot)
		if err != nil {
			return fmt.Errorf("development root: %w", err)
		}
		*devRoot, err = filepath.Abs(resolved)
		if err != nil {
			return err
		}
		if *devRoot == "/" {
			return fmt.Errorf("development root must be a specific directory")
		}
		info, err := os.Stat(*devRoot)
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("development root must be a directory")
		}
	}
	var listener net.Listener
	var err error
	if *dev {
		listener, err = tosapp.ListenLoopback(*listen)
	} else {
		if err := tosapp.RequireNonRoot(); err != nil {
			return err
		}
		listener, err = tosapp.SystemdListener()
	}
	if err != nil {
		return err
	}
	files, err := nasfiles.NewHandler(nasfiles.Options{AppID: config.ID})
	if err != nil {
		return err
	}
	defer files.Close()
	downloadClient := tosapp.NewPlatformClient()
	downloadClient.Timeout = 24 * time.Hour
	defer downloadClient.CloseIdleConnections()
	app := &application{files: files, downloadClient: downloadClient, devRoot: *devRoot, slots: make(chan struct{}, 2), config: config, web: *web, dev: *dev, verify: verifySession(tosapp.NewPlatformClient())}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	log.Printf("%s %s listening on %s (development=%t)", config.ID, config.Version, listener.Addr(), *dev)
	return tosapp.Serve(ctx, tosapp.NewHTTPServer(app), listener, tosapp.ServeOptions{})
}
