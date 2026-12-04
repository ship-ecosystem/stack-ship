package stack

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type Docker struct {
	Dir             string
	BaseComposeFile string
	ProxyCompose    string
	Stdin           io.Reader
	Stdout, Stderr  io.Writer
	IgnoreEnv       []string
	Progress        func(string, func(io.Writer) error) error
}

func (d Docker) composeArgs(args ...string) ([]string, error) {
	base := d.BaseComposeFile
	if base == "" {
		base = ComposeFile
	}
	command := []string{"compose", "--project-directory", d.Dir, "--env-file", EnvFile, "-f", base}
	if d.ProxyCompose != "" {
		command = append(command, "-f", d.ProxyCompose)
	}
	if _, err := os.Stat(filepath.Join(d.Dir, Override)); err == nil {
		command = append(command, "-f", Override)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, err
	}
	return append(command, args...), nil
}

func (d Docker) Compose(ctx context.Context, args ...string) error {
	command, err := d.composeArgs(args...)
	if err != nil {
		return err
	}
	return d.run(ctx, command...)
}

func (d Docker) ComposeBuild(ctx context.Context) error {
	args, err := d.composeArgs("build", "--pull")
	if err != nil {
		return err
	}
	return d.build(ctx, args...)
}

func (d Docker) build(ctx context.Context, args ...string) error {
	args = slices.Insert(args, 1, "--progress", "plain")
	args = append(args, "--build-arg", "SHIP_IMAGE_PATCH_DATE="+time.Now().UTC().Format(time.DateOnly))
	if d.Progress == nil {
		return d.run(ctx, args...)
	}
	return d.Progress("Building images", func(log io.Writer) error {
		d.Stdout, d.Stderr = log, log
		return d.run(ctx, args...)
	})
}

func (d Docker) ComposeCapture(ctx context.Context, args ...string) ([]byte, error) {
	command, err := d.composeArgs(args...)
	if err != nil {
		return nil, err
	}
	return d.capture(ctx, command...)
}

func (d Docker) Version(ctx context.Context, args ...string) (string, error) {
	data, err := d.capture(ctx, args...)
	return strings.TrimSpace(string(data)), err
}

func (d Docker) command(ctx context.Context, args ...string) *exec.Cmd {
	command := exec.CommandContext(ctx, "docker", args...)
	command.Dir = d.Dir
	if len(d.IgnoreEnv) > 0 {
		command.Env = slices.DeleteFunc(os.Environ(), func(entry string) bool {
			key, _, _ := strings.Cut(entry, "=")
			return slices.Contains(d.IgnoreEnv, key)
		})
	}
	return command
}

func (d Docker) capture(ctx context.Context, args ...string) ([]byte, error) {
	command := d.command(ctx, args...)
	output, err := command.Output()
	if err != nil {
		var exit *exec.ExitError
		if errors.As(err, &exit) && len(exit.Stderr) > 0 {
			return nil, fmt.Errorf("docker %s: %w: %s", args[0], err, strings.TrimSpace(string(exit.Stderr)))
		}
		return nil, fmt.Errorf("docker %s: %w", args[0], err)
	}
	return output, nil
}

func (d Docker) run(ctx context.Context, args ...string) error {
	command := d.command(ctx, args...)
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

func (d Docker) NetworkExists(ctx context.Context, name string) (bool, error) {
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
	found, err := d.NetworkExists(ctx, name)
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
	if found, retryErr := d.NetworkExists(ctx, name); retryErr == nil && found {
		return false, nil
	}
	return false, fmt.Errorf("create Docker network %s: %w\n%s", name, err, strings.TrimSpace(string(output)))
}
