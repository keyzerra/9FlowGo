package http

import (
	"bytes"
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"errors"
	"net/http"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Pictures of custom providers (9FlowGo only). The dashboard asks for them at
// /providers/{id}.png, where the logos of the built-in providers are; without
// one of its own a custom provider has the logo of 9FlowGo.

const (
	maxProviderImage = 256 << 10
	defaultImage     = "favicon.svg"
)

// imageTypes leaves out SVG, which can hold scripts. The dashboard sends PNG.
var imageTypes = []string{"image/png", "image/jpeg", "image/webp"}

// parseImage reads a data URL; an empty one means no picture.
func parseImage(url string) ([]byte, error) {
	if url == "" {
		return nil, nil
	}
	_, data, ok := strings.Cut(url, ";base64,")
	if !ok || !strings.HasPrefix(url, "data:image/") {
		return nil, badRequest("The picture must be a PNG, JPEG or WebP image")
	}
	if base64.StdEncoding.DecodedLen(len(data)) > maxProviderImage+2 {
		return nil, badRequest("The picture is larger than 256 KB")
	}
	b, err := base64.StdEncoding.DecodeString(data)
	if err != nil || !slices.Contains(imageTypes, http.DetectContentType(b)) {
		return nil, badRequest("The picture must be a PNG, JPEG or WebP image")
	}
	return b, nil
}

// serveProviderImage answers /providers/{name}.png for a custom provider, named
// by its id or prefix. false: it is none, or the name of a built-in one.
func (s *Server) serveProviderImage(w http.ResponseWriter, r *http.Request) bool {
	dir, file := path.Split(r.URL.Path)
	name, png := strings.CutSuffix(file, ".png")
	if dir != "/providers/" || !png || s.Nodes == nil || originalUI.isFile("providers/"+file) {
		return false
	}
	id, ok := s.customProvider(r.Context(), name)
	if !ok {
		return false
	}
	var image []byte
	if s.Nodes.Images != nil && id != "" {
		var err error
		if image, err = s.Nodes.Images.Image(r.Context(), id); err != nil && !errors.Is(err, shared.ErrNotFound) {
			writeDomainError(w, err)
			return true
		}
	}
	if len(image) == 0 {
		originalUI.serveFile(w, r, defaultImage, http.StatusOK)
		return true
	}
	sum := sha256.Sum256(image)
	h := w.Header()
	h.Set("Content-Type", http.DetectContentType(image))
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", "no-cache")
	h.Set("ETag", `"`+hex.EncodeToString(sum[:12])+`"`)
	http.ServeContent(w, r, "", time.Time{}, bytes.NewReader(image))
	return true
}

// customProvider finds the node called name. The dashboard writes names in
// lower case. The id is empty for a node that is gone.
func (s *Server) customProvider(ctx context.Context, name string) (id string, ok bool) {
	nodes, err := s.Nodes.List(ctx)
	if err != nil {
		return "", false
	}
	for _, n := range nodes {
		if strings.EqualFold(n.ID, name) || strings.EqualFold(n.Prefix, name) {
			return n.ID, true
		}
	}
	return "", catalog.IsNodeID(name)
}
