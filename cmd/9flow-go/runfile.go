package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"time"
)

// runFile describes the gateway that runs on a data folder, for commands of
// the same user on the same computer. Stop is a word that ends this one run;
// who can read the file can also read the database beside it.
type runFile struct {
	PID  int    `json:"pid"`
	Addr string `json:"addr"`
	Stop string `json:"stop"`
	// Version is that of the running program, which an update may have replaced.
	Version string `json:"version,omitempty"`
}

func runPath(dataDir string) string { return filepath.Join(dataDir, "9flow-go.run") }

func newRunFile(addr string) (runFile, error) {
	b := make([]byte, 32)
	if _, err := rand.Read(b); err != nil {
		return runFile{}, err
	}
	return runFile{PID: os.Getpid(), Addr: addr, Stop: hex.EncodeToString(b), Version: version}, nil
}

func (r runFile) write(dataDir string) error {
	b, err := json.Marshal(r)
	if err != nil {
		return err
	}
	_ = os.Remove(runPath(dataDir)) // a file left behind keeps its own rights
	return os.WriteFile(runPath(dataDir), b, 0o600)
}

// remove takes the file away unless a later run has written its own.
func (r runFile) remove(dataDir string) {
	if now, ok := readRunFile(dataDir); ok && now.Stop == r.Stop {
		_ = os.Remove(runPath(dataDir))
	}
}

func readRunFile(dataDir string) (r runFile, ok bool) {
	b, err := os.ReadFile(runPath(dataDir))
	return r, err == nil && json.Unmarshal(b, &r) == nil && r.Stop != ""
}

// stopRunning ends the gateway r describes and waits until it is gone.
func stopRunning(r runFile) error {
	base := localURL(r.Addr)
	req, err := http.NewRequest(http.MethodPost, base+"/api/local/stop", nil)
	if err != nil {
		return err
	}
	req.Header.Set("X-9FlowGo-Stop", r.Stop)
	resp, err := probeClient.Do(req)
	if err != nil {
		return err
	}
	_ = resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("it answered with HTTP %d", resp.StatusCode)
	}
	for range 150 {
		if !isOurs(base) {
			return nil
		}
		time.Sleep(100 * time.Millisecond)
	}
	return errors.New("it is still running")
}
