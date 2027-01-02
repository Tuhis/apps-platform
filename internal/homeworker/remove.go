package homeworker

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/url"
	"os"
	"os/exec"
	"strings"

	"github.com/Tuhis/apps-platform/internal/docker"
)

// Remove takes away all that the home worker made outside its own directories: in
// Docker, in the firewall and in systemd. The home worker must have ended. What else is
// there isn't ours, and stays.
func Remove(ctx context.Context, set Settings) error {
	d := docker.New(set.Socket, "v1.44")
	ours := func(path, label string, v any) error {
		return d.Call(ctx, "GET", path+url.Values{"all": {"1"}, "filters": {`{"label":["` + label + `"]}`}}.Encode(), nil, v)
	}
	var containers []struct{ Id string }
	if err := ours("/containers/json?", labelApp, &containers); err != nil {
		return fmt.Errorf("Docker has to run, or what is in it would stay: %w", err)
	}
	var err error
	for _, c := range containers {
		err = errors.Join(err, d.Remove(ctx, c.Id))
	}
	var networks []struct{ Id string }
	err = errors.Join(err, ours("/networks?", labelApp, &networks))
	for _, n := range networks {
		err = errors.Join(err, d.RemoveNetwork(ctx, n.Id))
	}
	var images []imageInfo
	err = errors.Join(err, ours("/images/json?", labelImage, &images))
	for _, i := range images {
		names := i.RepoTags
		if len(names) == 0 {
			names = []string{i.ID}
		}
		for _, name := range names {
			if name == i.ID || strings.HasPrefix(name, "apps-home/") {
				err = errors.Join(err, d.RemoveImage(ctx, name))
			}
		}
	}
	err = errors.Join(err, docker.Ignore(d.Call(ctx, "DELETE", "/volumes/"+cacheVolume, nil, nil), http.StatusNotFound),
		// If something else uses it, it isn't only ours.
		docker.Ignore(d.RemoveImage(ctx, set.Builder), http.StatusConflict))

	if _, missing := nft(ctx, "", "list", "table", "inet", tableName); missing == nil {
		_, problem := nft(ctx, "", "delete", "table", "inet", tableName)
		err = errors.Join(err, problem)
	}
	exec.CommandContext(ctx, "systemctl", "stop", slice).Run()
	exec.CommandContext(ctx, "systemctl", "revert", slice).Run() // its limits
	if b, _ := os.ReadFile("/sys/kernel/security/apparmor/profiles"); strings.Contains(string(b), profileName+" ") {
		cmd := exec.CommandContext(ctx, "apparmor_parser", "--remove")
		cmd.Stdin = strings.NewReader(profile)
		if out, problem := cmd.CombinedOutput(); problem != nil {
			err = errors.Join(err, fmt.Errorf("removing the builder's AppArmor profile: %w: %.300s", problem, out))
		}
	}
	return err
}
