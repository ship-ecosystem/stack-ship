package main

import (
	"errors"
	"fmt"
	"strconv"
	"strings"
	"unicode"

	"github.com/ship-ecosystem/stack-ship/internal/stack"
	"github.com/ship-ecosystem/stack-ship/internal/ui"
)

func showUpstreams(term *ui.Terminal, args []string) error {
	set := flags("upstreams", "upstreams --release PATH [--network NAME]")
	path := set.String("release", "", "App release directory or release.json")
	network := set.String("network", "", "Check that the release requires this shared Docker network")
	if err := parse(set, args); err != nil {
		return err
	}
	if *path == "" {
		return errors.New("supply an app release directory or manifest with --release")
	}
	release, err := stack.ReadAppRelease(*path)
	if err != nil {
		return err
	}
	if *network != "" {
		if err := release.CheckNetwork(*network); err != nil {
			return err
		}
	}
	if len(release.HTTP) == 0 {
		term.Hint("This release declares no HTTP upstreams.")
		return nil
	}
	rows := make([][]string, 0, len(release.HTTP))
	for _, upstream := range release.HTTP {
		rows = append(rows, []string{upstream.Address(), displayRole(upstream.Role)})
	}
	term.Table([]string{"Upstream", "Role"}, rows)
	return nil
}

func pickUpstream(term *ui.Terminal, upstreams []stack.ReleaseUpstream) (string, error) {
	choices := []ui.Option{{Key: "manual", Label: "Enter a service and port manually"}}
	for i, upstream := range upstreams {
		choices = append(choices, ui.Option{Key: strconv.Itoa(i), Label: upstream.Address(), Detail: displayRole(upstream.Role)})
	}
	key, err := term.Select("Upstream from the app release", "Choose an HTTP endpoint on the shared network.", choices, "manual")
	if err != nil || key == "manual" {
		return "", err
	}
	index, err := strconv.Atoi(key)
	if err != nil || index < 0 || index >= len(upstreams) {
		return "", fmt.Errorf("invalid upstream selection %q", key)
	}
	return upstreams[index].Address(), nil
}

func displayRole(role string) string {
	return singleLine(strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return ' '
		}
		return r
	}, role))
}
