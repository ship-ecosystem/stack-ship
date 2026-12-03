package stack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

type Docker struct {
	Dir            string
	Stdin          io.Reader
	Stdout, Stderr io.Writer
}

func (d Docker) Compose(ctx context.Context, args ...string) error {
	command := []string{"compose", "--project-directory", d.Dir, "--env-file", EnvFile, "-f", ComposeFile}
	if _, err := os.Stat(filepath.Join(d.Dir, Override)); err == nil {
		command = append(command, "-f", Override)
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	return d.run(ctx, append(command, args...)...)
}

func (d Docker) run(ctx context.Context, args ...string) error {
	command := exec.CommandContext(ctx, "docker", args...)
	command.Dir = d.Dir
	command.Stdin = d.Stdin
	command.Stdout = d.Stdout
	command.Stderr = d.Stderr
	if err := command.Run(); err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		if errors.Is(err, exec.ErrNotFound) {
			return errors.New("Docker CLI is missing; install Docker with the Compose plugin")
		}
		return fmt.Errorf("docker %s: %w", args[0], err)
	}
	return nil
}

func (d Docker) inspectNetwork(ctx context.Context, name string) (bool, error) {
	cmd := exec.CommandContext(ctx, "docker", "network", "inspect", "--format", "{{.Driver}} {{.Scope}} {{.Internal}}", name)
	cmd.Dir = d.Dir
	output, err := cmd.CombinedOutput()
	if err != nil {
		if ctx.Err() != nil {
			return false, ctx.Err()
		}
		if strings.Contains(string(output), "No such network") || strings.Contains(string(output), "network "+name+" not found") {
			return false, nil
		}
		if errors.Is(err, exec.ErrNotFound) {
			return false, errors.New("Docker CLI is missing; install Docker with the Compose plugin")
		}
		return false, fmt.Errorf("inspect Docker network %s: %w\n%s", name, err, strings.TrimSpace(string(output)))
	}
	if strings.TrimSpace(string(output)) != "bridge local false" {
		return false, fmt.Errorf("network %s must be a local Docker bridge with external connectivity (found %s)", name, strings.TrimSpace(string(output)))
	}
	return true, nil
}

func (d Docker) EnsureNetwork(ctx context.Context, name string) (created bool, err error) {
	found, err := d.inspectNetwork(ctx, name)
	if err != nil || found {
		return false, err
	}
	cmd := exec.CommandContext(ctx, "docker", "network", "create", "--driver", "bridge", "--label", "io.ship.stack.shared=true", name)
	cmd.Dir = d.Dir
	output, err := cmd.CombinedOutput()
	if err == nil {
		return true, nil
	}
	// Another stack may have created the same network in the meantime.
	if found, retryErr := d.inspectNetwork(ctx, name); retryErr == nil && found {
		return false, nil
	}
	return false, fmt.Errorf("create Docker network %s: %w\n%s", name, err, strings.TrimSpace(string(output)))
}
