// Package release fetches the latest released version from a JSON URL
// (e.g. https://api.github.com/repos/OWNER/REPO/releases/latest, or any
// endpoint returning {"version":"x.y.z"}).
package release

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"time"
)

// Checker implements version.LatestSource.
type Checker struct {
	URL    string
	Client *http.Client
}

func (c Checker) Latest(ctx context.Context) (string, error) {
	client := c.Client
	if client == nil {
		client = &http.Client{Timeout: 4 * time.Second}
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.URL, nil)
	if err != nil {
		return "", err
	}
	req.Header.Set("Accept", "application/json")
	resp, err := client.Do(req)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("release check: HTTP %d", resp.StatusCode)
	}
	var body struct {
		Version string `json:"version"`
		TagName string `json:"tag_name"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, 1<<20)).Decode(&body); err != nil {
		return "", err
	}
	v := body.Version
	if v == "" {
		v = body.TagName
	}
	if len(v) > 64 {
		return "", fmt.Errorf("release check: version too long")
	}
	return v, nil
}
