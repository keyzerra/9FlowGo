package cli

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"flag"
	"fmt"
	"io"
	"mime"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"
)

const videoHelp = `usage: 9flow-go xai video --prompt "..." [options]

Generate a video through the local gateway (needs an xAI connection) and save it as MP4.

Options:
  --prompt <text>         video description (required)
  --output <file>         output path (default: video.mp4)
  --model <id>            model (default: xai/grok-imagine-video)
  --duration <seconds>    video duration
  --aspect-ratio <ratio>  e.g. 16:9, 9:16, 1:1
  --resolution <res>      480p | 720p | 1080p
  --image <path-or-url>   image input for image-to-video
  --timeout <seconds>     max wait for the job (default: 600)
  --server <url>          gateway (default: http://127.0.0.1:$PORT or 20128)
  --api-key <key>         gateway API key (or env ROUTER_API_KEY)
`

var (
	videoDone   = map[string]bool{"done": true, "completed": true, "succeeded": true}
	videoFailed = map[string]bool{"failed": true, "error": true, "expired": true, "cancelled": true}
)

// maxVideoBytes bounds the download.
const maxVideoBytes = 2 << 30

// XAIVideo implements `9flow-go xai video`.
func XAIVideo(args []string, stdout io.Writer) error {
	fs := flag.NewFlagSet("xai video", flag.ContinueOnError)
	fs.Usage = func() { fmt.Fprint(stdout, videoHelp) }
	port := os.Getenv("PORT")
	if port == "" {
		port = "20128"
	}
	prompt := fs.String("prompt", "", "")
	output := fs.String("output", "video.mp4", "")
	model := fs.String("model", "xai/grok-imagine-video", "")
	duration := fs.Int("duration", 0, "")
	aspect := fs.String("aspect-ratio", "", "")
	res := fs.String("resolution", "", "")
	image := fs.String("image", "", "")
	timeout := fs.Int("timeout", 600, "")
	server := fs.String("server", "http://127.0.0.1:"+port, "")
	apiKey := fs.String("api-key", os.Getenv("ROUTER_API_KEY"), "")
	if err := fs.Parse(args); err != nil {
		return err
	}
	if strings.TrimSpace(*prompt) == "" {
		fs.Usage()
		return fmt.Errorf("--prompt is required")
	}
	c, err := NewClient(*server, "")
	if err != nil {
		return err
	}
	body := map[string]any{"model": *model, "prompt": *prompt}
	if *duration > 0 {
		body["duration"] = *duration
	}
	if *aspect != "" {
		body["aspect_ratio"] = *aspect
	}
	if *res != "" {
		body["resolution"] = *res
	}
	if *image != "" {
		img, err := imageInput(*image)
		if err != nil {
			return err
		}
		body["image"] = map[string]any{"url": img}
	}
	connID := "" // pins polling to the connection that created the job
	call := func(method, path string, in, out any) (http.Header, error) {
		var rd io.Reader
		if in != nil {
			b, _ := json.Marshal(in)
			rd = bytes.NewReader(b)
		}
		req, _ := http.NewRequest(method, c.Base+path, rd)
		req.Header.Set("Content-Type", "application/json")
		if *apiKey != "" {
			req.Header.Set("Authorization", "Bearer "+*apiKey)
		}
		if conn := connID; conn != "" {
			req.Header.Set("X-Connection-Id", conn)
		}
		resp, err := c.HTTP.Do(req)
		if err != nil {
			return nil, err
		}
		defer resp.Body.Close()
		b, _ := io.ReadAll(io.LimitReader(resp.Body, 4<<20))
		if resp.StatusCode >= 300 {
			return nil, fmt.Errorf("HTTP %d: %s", resp.StatusCode, truncate(strings.TrimSpace(string(b)), 300))
		}
		return resp.Header, json.Unmarshal(b, out)
	}
	var job struct {
		RequestID string `json:"request_id"`
		ID        string `json:"id"`
	}
	h, err := call("POST", "/v1/videos/generations", body, &job)
	if err != nil {
		return fmt.Errorf("create video job: %w", err)
	}
	connID = h.Get("X-Connection-Id")
	id := firstNonEmpty(job.RequestID, job.ID)
	if id == "" {
		return fmt.Errorf("gateway returned no job id")
	}
	provider, _, _ := strings.Cut(*model, "/")
	fmt.Fprintf(stdout, "job %s started\n", id)
	deadline := time.Now().Add(time.Duration(*timeout) * time.Second)
	var videoURL string
	for {
		if time.Now().After(deadline) {
			return fmt.Errorf("timed out after %ds waiting for job %s", *timeout, id)
		}
		var st struct {
			Status   string  `json:"status"`
			Progress float64 `json:"progress"`
			Video    struct {
				URL string `json:"url"`
			} `json:"video"`
			URL   string `json:"url"`
			Error any    `json:"error"`
		}
		if _, err := call("GET", "/v1/videos/"+url.PathEscape(id)+"?provider="+url.QueryEscape(provider), nil, &st); err != nil {
			return fmt.Errorf("poll: %w", err)
		}
		s := strings.ToLower(st.Status)
		if videoFailed[s] {
			return fmt.Errorf("video job %s: %v", s, st.Error)
		}
		videoURL = firstNonEmpty(st.Video.URL, st.URL)
		if videoDone[s] || (s == "" && videoURL != "") {
			break
		}
		fmt.Fprintf(stdout, "  %s %.0f%%\n", firstNonEmpty(s, "pending"), st.Progress)
		time.Sleep(5 * time.Second)
	}
	if videoURL == "" {
		return fmt.Errorf("job finished without a video URL")
	}
	if err := download(c.HTTP, videoURL, *output); err != nil {
		return err
	}
	fmt.Fprintf(stdout, "saved %s\n", *output)
	return nil
}

func imageInput(s string) (string, error) {
	if strings.HasPrefix(s, "http://") || strings.HasPrefix(s, "https://") || strings.HasPrefix(s, "data:") {
		return s, nil
	}
	b, err := os.ReadFile(s)
	if err != nil {
		return "", err
	}
	if len(b) > 20<<20 {
		return "", fmt.Errorf("image is larger than 20 MB")
	}
	mt := mime.TypeByExtension(strings.ToLower(filepath.Ext(s)))
	if mt == "" {
		mt = http.DetectContentType(b)
	}
	return "data:" + mt + ";base64," + base64.StdEncoding.EncodeToString(b), nil
}

func download(hc *http.Client, src, dst string) error {
	u, err := url.Parse(src)
	if err != nil || (u.Scheme != "https" && u.Scheme != "http") {
		return fmt.Errorf("video URL is not http(s)")
	}
	cl := *hc
	cl.Timeout = 30 * time.Minute
	cl.Jar = nil
	resp, err := cl.Get(src)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	if resp.StatusCode != 200 {
		return fmt.Errorf("download: HTTP %d", resp.StatusCode)
	}
	tmp, err := os.CreateTemp(filepath.Dir(dst), "."+filepath.Base(dst)+".part-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	n, err := io.Copy(tmp, io.LimitReader(resp.Body, maxVideoBytes+1))
	if cerr := tmp.Close(); err == nil {
		err = cerr
	}
	if err != nil {
		return err
	}
	if n > maxVideoBytes {
		return fmt.Errorf("video is larger than 2 GB")
	}
	return os.Rename(tmp.Name(), dst)
}

func firstNonEmpty(v ...string) string {
	for _, s := range v {
		if s != "" {
			return s
		}
	}
	return ""
}
