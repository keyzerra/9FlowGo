package odysseus

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/adapter/outbound/proc"
	app "github.com/keyzerra/9FlowGo/internal/application/odysseus"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

const (
	repo = "odysseus-dev/odysseus"
	// commitsURL is the feed of the stable branch: unlike GitHub's API it has
	// no limit of 60 requests an hour.
	commitsURL = "https://github.com/" + repo + "/commits/main.atom"
	// commitFile keeps the commit of an installation: Odysseus changes more
	// often than its version number.
	commitFile = ".9flow-go-commit"
)

var commitID = regexp.MustCompile(`Grit::Commit/([0-9a-f]{40})`)

func (l *Local) fetchText(ctx context.Context, url string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return "", err
	}
	client := l.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("GitHub answered with status %d", resp.StatusCode)
	}
	b, err := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
	return string(b), err
}

// newest is the last commit of the stable branch.
func (l *Local) newest(ctx context.Context) (string, error) {
	from := l.Commits
	if from == "" {
		from = commitsURL
	}
	feed, err := l.fetchText(ctx, from)
	if err != nil {
		return "", err
	}
	if m := commitID.FindStringSubmatch(feed); m != nil {
		return m[1], nil
	}
	return "", errors.New("GitHub did not name the newest version")
}

// commit is that of the installed program, or "".
func (l *Local) commit(ctx context.Context) string {
	if b, err := os.ReadFile(filepath.Join(l.Dir(), commitFile)); err == nil {
		return strings.TrimSpace(string(b))
	}
	if !exists(filepath.Join(l.Dir(), ".git")) {
		return ""
	}
	cmd := exec.CommandContext(ctx, "git", "rev-parse", "HEAD")
	cmd.Dir = l.Dir()
	proc.Hide(cmd)
	out, _ := cmd.Output()
	return strings.TrimSpace(string(out))
}

func label(version, commit string) string {
	if len(commit) >= 7 {
		return strings.TrimSpace(version + " (" + commit[:7] + ")")
	}
	return version
}

// Latest compares the installed version with the newest one, without fetching it.
func (l *Local) Latest(ctx context.Context) (app.Versions, error) {
	if !l.Installed() {
		return app.Versions{}, fmt.Errorf("%w: Odysseus is not installed on this computer", shared.ErrInvalid)
	}
	ctx, cancel := context.WithTimeout(ctx, 20*time.Second)
	defer cancel()
	id, err := l.newest(ctx)
	if err != nil {
		return app.Versions{}, fmt.Errorf("could not look up the newest version: %w", err)
	}
	have := l.commit(ctx)
	v := app.Versions{Current: label(l.Version(), have), Newer: id != have}
	number := ""
	if !v.Newer {
		number = l.Version()
	} else if src, err := l.fetchText(ctx, "https://raw.githubusercontent.com/"+repo+"/"+id+"/src/constants.py"); err == nil {
		if m := versionLine.FindStringSubmatch(src); m != nil {
			number = m[1]
		}
	}
	v.Latest = label(number, id)
	return v, nil
}
