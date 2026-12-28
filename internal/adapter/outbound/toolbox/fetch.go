package toolbox

import (
	"archive/tar"
	"archive/zip"
	"compress/gzip"
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path"
	"path/filepath"
	"strings"
)

const maxUnpacked = 4 << 30

func get(ctx context.Context, client *http.Client, url string) (*http.Response, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, url, nil)
	if err != nil {
		return nil, err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		resp.Body.Close()
		return nil, fmt.Errorf("%s answered with status %d", req.URL.Host, resp.StatusCode)
	}
	return resp, nil
}

func text(ctx context.Context, client *http.Client, url string) (string, error) {
	resp, err := get(ctx, client, url)
	if err != nil {
		return "", err
	}
	defer resp.Body.Close()
	b, err := io.ReadAll(io.LimitReader(resp.Body, 16<<20))
	return string(b), err
}

// sumOf finds name in the output of sha256sum.
func sumOf(list, name string) string {
	for _, line := range strings.Split(list, "\n") {
		if f := strings.Fields(line); len(f) == 2 && strings.TrimPrefix(f[1], "*") == name {
			return f[0]
		}
	}
	return ""
}

type writerFunc func([]byte) (int, error)

func (w writerFunc) Write(p []byte) (int, error) { return w(p) }

// download saves url as file and refuses it when its checksum is another one.
func (m *Manager) download(ctx context.Context, id, url, sum, file string) error {
	if len(sum) != 64 {
		return errors.New("there is no checksum for this download")
	}
	resp, err := get(ctx, m.HTTP, url)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	f, err := os.OpenFile(file, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	h := sha256.New()
	done, shown := int64(0), int64(-1)
	progress := writerFunc(func(p []byte) (int, error) {
		if done += int64(len(p)); done>>20 != shown {
			shown = done >> 20
			line := fmt.Sprintf("%d MB", shown)
			if resp.ContentLength > 0 {
				line = fmt.Sprintf("%d / %d MB", shown, resp.ContentLength>>20)
			}
			m.line(id, line)
		}
		return len(p), nil
	})
	_, err = io.Copy(io.MultiWriter(f, h, progress), resp.Body)
	m.line(id, "")
	if err = errors.Join(err, f.Close()); err != nil {
		return err
	}
	if got := hex.EncodeToString(h.Sum(nil)); !strings.EqualFold(got, sum) {
		_ = os.Remove(file)
		return errors.New("the checksum of the download is wrong")
	}
	return nil
}

// extractor writes archive entries below dir and nowhere else.
type extractor struct {
	dir   string
	total int64
}

func (x *extractor) path(name string) (string, error) {
	local := filepath.FromSlash(strings.TrimSuffix(strings.TrimPrefix(name, "./"), "/"))
	if local == "" || local == "." {
		return "", nil
	}
	if !filepath.IsLocal(local) {
		return "", fmt.Errorf("unsafe path %q in the archive", name)
	}
	return filepath.Join(x.dir, local), nil
}

func (x *extractor) file(name string, mode os.FileMode, size int64, r io.Reader) error {
	to, err := x.path(name)
	if err != nil || to == "" {
		return err
	}
	if x.total += size; x.total > maxUnpacked {
		return errors.New("the archive is too large")
	}
	if err := os.MkdirAll(filepath.Dir(to), 0o755); err != nil {
		return err
	}
	f, err := os.OpenFile(to, os.O_CREATE|os.O_WRONLY|os.O_TRUNC, 0o644|mode&0o111)
	if err != nil {
		return err
	}
	_, err = io.CopyN(f, r, size)
	return errors.Join(err, f.Close())
}

// Untar unpacks a .tar.gz. strip leaves out the folder that holds everything.
func Untar(r io.Reader, dir string, strip bool) error {
	gz, err := gzip.NewReader(r)
	if err != nil {
		return err
	}
	x := &extractor{dir: dir}
	type link struct{ name, to string }
	var links []link // made last, so that no file is written through one
	for tr := tar.NewReader(gz); ; {
		h, err := tr.Next()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return err
		}
		name := strings.TrimPrefix(h.Name, "./")
		if strip {
			_, name, _ = strings.Cut(name, "/")
		}
		switch h.Typeflag {
		case tar.TypeDir:
			to, err := x.path(name)
			if err != nil {
				return err
			}
			if to != "" {
				if err := os.MkdirAll(to, 0o755); err != nil {
					return err
				}
			}
		case tar.TypeReg:
			if err := x.file(name, os.FileMode(h.Mode), h.Size, tr); err != nil {
				return err
			}
		case tar.TypeSymlink:
			links = append(links, link{name, h.Linkname})
		}
	}
	for _, l := range links {
		at, err := x.path(l.name)
		if err != nil || at == "" {
			return err
		}
		if path.IsAbs(l.to) || !filepath.IsLocal(filepath.FromSlash(path.Join(path.Dir(l.name), l.to))) {
			return fmt.Errorf("unsafe link %q in the archive", l.name)
		}
		if err := os.MkdirAll(filepath.Dir(at), 0o755); err != nil {
			return err
		}
		_ = os.Remove(at)
		if err := os.Symlink(l.to, at); err != nil {
			return err
		}
	}
	return nil
}

func unzip(file, dir string, strip bool) error {
	z, err := zip.OpenReader(file)
	if err != nil {
		return err
	}
	defer z.Close()
	x := &extractor{dir: dir}
	for _, e := range z.File {
		if !e.Mode().IsRegular() {
			continue
		}
		name := strings.ReplaceAll(e.Name, `\`, "/")
		if strip {
			_, name, _ = strings.Cut(name, "/")
		}
		r, err := e.Open()
		if err != nil {
			return err
		}
		err = x.file(name, e.Mode(), int64(e.UncompressedSize64), r)
		r.Close()
		if err != nil {
			return err
		}
	}
	return nil
}

func unpack(file, dir string, strip bool) error {
	if strings.HasSuffix(file, ".zip") {
		return unzip(file, dir, strip)
	}
	f, err := os.Open(file)
	if err != nil {
		return err
	}
	defer f.Close()
	return Untar(f, dir, strip)
}
