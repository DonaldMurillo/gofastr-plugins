package main

import (
	"context"
	"fmt"
	"net"
	"os"
	"os/exec"
	"time"

	"github.com/DonaldMurillo/gofastr/core/cliplugin"
)

type child struct {
	cmd  *exec.Cmd
	done chan struct{}
	err  error
}

func startChild(ctx context.Context, cmd *exec.Cmd) (*child, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	ownChildGroup(cmd)
	if err := cmd.Start(); err != nil {
		return nil, err
	}
	p := &child{cmd: cmd, done: make(chan struct{})}
	go func() {
		p.err = cmd.Wait()
		close(p.done)
	}()
	return p, nil
}

func (p *child) stop(graceful bool) {
	if graceful && terminateChild(p.cmd) == nil {
		timer := time.NewTimer(2 * time.Second)
		defer timer.Stop()
		select {
		case <-p.done:
		case <-timer.C:
		}
	}
	killChildGroup(p.cmd)
	<-p.done
}

func runChild(ctx context.Context, cmd *exec.Cmd) error {
	p, err := startChild(ctx, cmd)
	if err != nil {
		return err
	}
	defer p.stop(false)
	select {
	case <-p.done:
		return p.err
	case <-ctx.Done():
		return ctx.Err()
	}
}

func runDev(ctx context.Context, dir string, cfg config, args []string) error {
	listener, err := net.Listen("tcp", cfg.devAddr)
	if err != nil {
		return fmt.Errorf("frontend address %s: %w", cfg.devAddr, err)
	}
	listener.Close()
	npm, err := npmCommand(dir, "run", cfg.DevScript)
	if err != nil {
		return err
	}
	npm.Env = append(npm.Environ(), devURLEnv+"="+cfg.DevURL)
	frontend, err := startChild(ctx, npm)
	if err != nil {
		return fmt.Errorf("start frontend: %w", err)
	}
	defer frontend.stop(false)
	if err := waitForFrontend(ctx, frontend, cfg.devAddr); err != nil {
		return err
	}
	backendCmd, err := cliplugin.BuiltinCommand(context.Background(), append([]string{"dev"}, args...)...)
	if err != nil {
		return err
	}
	backendCmd.Stdout, backendCmd.Stderr = os.Stdout, os.Stderr
	backendCmd.Env = append(backendCmd.Env, devURLEnv+"="+cfg.DevURL)
	backend, err := startChild(ctx, backendCmd)
	if err != nil {
		return fmt.Errorf("start gofastr dev: %w", err)
	}
	defer backend.stop(true)
	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-frontend.done:
		return frontendError(frontend.err)
	case <-backend.done:
		return backend.err
	}
}

func frontendError(err error) error {
	if err == nil {
		return fmt.Errorf("frontend exited")
	}
	return fmt.Errorf("frontend exited: %w", err)
}

func waitForFrontend(ctx context.Context, p *child, addr string) error {
	ctx, cancel := context.WithTimeout(ctx, 30*time.Second)
	defer cancel()
	ticker := time.NewTicker(100 * time.Millisecond)
	defer ticker.Stop()
	dialer := net.Dialer{Timeout: 200 * time.Millisecond}
	for {
		if conn, err := dialer.DialContext(ctx, "tcp", addr); err == nil {
			conn.Close()
			return nil
		}
		select {
		case <-p.done:
			return frontendError(p.err)
		case <-ctx.Done():
			return fmt.Errorf("waiting for frontend at %s: %w", addr, ctx.Err())
		case <-ticker.C:
		}
	}
}
