package stack

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

func ScheduleTrust(ctx context.Context, dir, environment string, remove bool) error {
	if !remove {
		policy, err := LoadTrustPolicy(dir, environment)
		if err != nil {
			return err
		}
		if policy == nil || (policy.Source != "cloudflare" && len(policy.Task) == 0) {
			return errors.New("daily refresh requires Cloudflare or a configured IP address task")
		}
	}
	program, err := exec.LookPath("crontab")
	if err != nil {
		return errors.New("crontab is unavailable; schedule ./ship trust refresh with your system scheduler")
	}
	identity := sha256.Sum256([]byte(dir + "\x00" + environment))
	marker := fmt.Sprintf(" # stack-ship-trusted-proxies-%x", identity[:12])
	list := exec.CommandContext(ctx, program, "-l")
	list.Env = append(os.Environ(), "LC_ALL=C")
	data, err := list.CombinedOutput()
	if err != nil {
		if !strings.Contains(string(data), "no crontab for") {
			return fmt.Errorf("read user crontab: %w", err)
		}
		data = nil
	}
	var lines []string
	if len(data) > 0 {
		for _, line := range strings.Split(strings.TrimSuffix(string(data), "\n"), "\n") {
			if !strings.HasSuffix(line, marker) {
				lines = append(lines, line)
			}
		}
	}
	if !remove {
		executable, err := os.Executable()
		if err != nil {
			return err
		}
		state := filepath.Join(dir, ".ship-stack")
		if err := ensureDir(dir, state); err != nil {
			return err
		}
		path := os.Getenv("PATH")
		if strings.ContainsAny(executable+dir+path, "\n\r") {
			return errors.New("cron paths cannot contain newlines")
		}
		command := "PATH=" + cronQuote(path) + " " + cronQuote(executable) + " --project-directory " + cronQuote(dir) + " trust refresh --environment " + environment
		command += " >>" + cronQuote(filepath.Join(state, "trust-"+environment+".log")) + " 2>&1"
		lines = append(lines, "17 3 * * * "+command+marker)
	}
	replacement := strings.Join(lines, "\n")
	if len(lines) > 0 {
		replacement += "\n"
	}
	if bytes.Equal(data, []byte(replacement)) {
		return nil
	}
	write := exec.CommandContext(ctx, program, "-")
	write.Stdin = strings.NewReader(replacement)
	if output, err := write.CombinedOutput(); err != nil {
		return fmt.Errorf("update user crontab: %w: %s", err, strings.TrimSpace(string(output)))
	}
	return nil
}

func cronQuote(value string) string {
	value = strings.ReplaceAll(value, "%", "\\%")
	return "'" + strings.ReplaceAll(value, "'", "'\"'\"'") + "'"
}
