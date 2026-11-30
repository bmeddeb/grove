// Grove's loopback reference host serves the packaged SDK demo and the Go API.
package main

import (
	"context"
	"crypto/rand"
	"errors"
	"flag"
	"fmt"
	"log"
	"net"
	"net/http"
	"os"
	"os/signal"
	"path/filepath"
	"syscall"
	"time"

	"github.com/bmeddeb/grove/core/auth"
	"github.com/bmeddeb/grove/core/service"
	"github.com/bmeddeb/grove/core/store"
)

func main() {
	port := flag.Uint("port", 8080, "loopback HTTP port (0 picks a free port)")
	build := flag.String("build", "examples/demo/build", "directory produced by examples/demo/build.sh")
	flag.Parse()
	if err := run(*port, *build); err != nil {
		log.Fatal(err)
	}
}

func run(port uint, build string) error {
	for _, name := range []string{"public/index.html", "public/app.js", "public/app.css", "agent.mjs"} {
		if _, err := os.Stat(filepath.Join(build, name)); err != nil {
			return fmt.Errorf("run bash examples/demo/build.sh first: %w", err)
		}
	}

	st, cleanup, err := openStore()
	if err != nil {
		return err
	}
	defer cleanup()
	defer st.Close()

	svc := service.New(st)
	svc.Tokens = auth.NewTokenService(rand.Text(), 8*time.Hour)
	host, err := seed(svc)
	if err != nil {
		return fmt.Errorf("seed the demo workspace: %w", err)
	}
	host.agentScript = filepath.Join(build, "agent.mjs")

	listener, err := net.Listen("tcp4", fmt.Sprintf("127.0.0.1:%d", port))
	if err != nil {
		return err
	}
	defer listener.Close()
	host.address = listener.Addr().String()
	server := &http.Server{
		Handler:           host.handler(svc.Handler(), filepath.Join(build, "public")),
		ReadHeaderTimeout: 5 * time.Second,
	}
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	go func() {
		<-ctx.Done()
		shutdown, cancel := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancel()
		_ = server.Shutdown(shutdown)
	}()

	log.Printf("Grove demo listening at http://%s", host.address)
	if err := server.Serve(listener); !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	return nil
}

func openStore() (*store.Store, func(), error) {
	if dsn := os.Getenv("GROVE_DEMO_POSTGRES_DSN"); dsn != "" {
		st, err := store.OpenPostgres(dsn)
		return st, func() {}, err
	}
	dir, err := os.MkdirTemp("", "grove-demo-*")
	if err != nil {
		return nil, nil, err
	}
	cleanup := func() { _ = os.RemoveAll(dir) }
	st, err := store.Open(filepath.Join(dir, "grove.db"))
	if err != nil {
		cleanup()
		return nil, nil, err
	}
	return st, cleanup, nil
}
