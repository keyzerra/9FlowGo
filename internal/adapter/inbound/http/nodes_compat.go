package http

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"github.com/keyzerra/9FlowGo/internal/application/management"
	"github.com/keyzerra/9FlowGo/internal/domain/catalog"
	"github.com/keyzerra/9FlowGo/internal/domain/shared"
)

// Provider nodes in the shape of 9router src/app/api/provider-nodes (route.js,
// [id]/route.js), for the original dashboard (web-ui/). Node ids are reported
// the 9router way.

func nodeType(n catalog.ProviderNode) string {
	if n.Embedding() {
		return "custom-embedding"
	}
	if n.Format == shared.FormatClaude {
		return "anthropic-compatible"
	}
	return "openai-compatible"
}

func compatNode(n catalog.ProviderNode) map[string]any {
	m := map[string]any{"id": n.ID, "type": nodeType(n), "name": n.Name, "prefix": n.Prefix, "baseUrl": n.BaseURL}
	if !n.CreatedAt.IsZero() {
		m["createdAt"], m["updatedAt"] = n.CreatedAt, n.UpdatedAt
	}
	switch {
	case n.Embedding():
	case n.Format == shared.FormatOpenAIResponses:
		m["apiType"] = "responses"
	case n.Format == shared.FormatOpenAI:
		m["apiType"] = "chat"
	}
	return m
}

// nodeFormat maps 9router (type, apiType) to a node format. API clients may
// send 9FlowGo formats in apiType without a type.
func nodeFormat(typ, apiType string) (shared.Format, error) {
	switch typ {
	case "", "openai-compatible":
		switch apiType {
		case "chat":
			return shared.FormatOpenAI, nil
		case "responses":
			return shared.FormatOpenAIResponses, nil
		case string(shared.FormatOpenAI), string(shared.FormatOpenAIResponses), string(shared.FormatClaude):
			if typ == "" {
				return shared.Format(apiType), nil
			}
		}
		return "", badRequest("Invalid OpenAI compatible API type")
	case "anthropic-compatible":
		return shared.FormatClaude, nil
	case "custom-embedding":
		return shared.FormatOpenAI, nil // the embeddings API is OpenAI's
	}
	return "", badRequest("Invalid provider node type")
}

// nodeBaseURL applies 9router's defaults and trims a pasted endpoint path.
func nodeBaseURL(f shared.Format, raw string) string {
	u := strings.TrimSpace(raw)
	if u == "" {
		if f == shared.FormatClaude {
			return "https://api.anthropic.com/v1"
		}
		return "https://api.openai.com/v1"
	}
	u = strings.TrimRight(u, "/")
	if f == shared.FormatClaude {
		u = strings.TrimSuffix(u, "/messages")
	}
	return strings.TrimSuffix(u, "/embeddings")
}

// findNode accepts a 9router-style id or 9FlowGo's own node id.
func (s *Server) findNode(r *http.Request, id string) (catalog.ProviderNode, bool, error) {
	ns, err := s.Nodes.List(r.Context())
	if err != nil {
		return catalog.ProviderNode{}, false, err
	}
	for _, n := range ns {
		if n.ID == id {
			return n, true, nil
		}
	}
	return catalog.ProviderNode{}, false, nil
}

type nodeBody struct {
	Name    string `json:"name"`
	Prefix  string `json:"prefix"`
	APIType string `json:"apiType"`
	BaseURL string `json:"baseUrl"`
	Type    string `json:"type"`
	// Image is a data URL, 9FlowGo only: absent = unchanged, "" = none.
	Image *string `json:"image"`
}

func writeNodeError(w http.ResponseWriter, err error) {
	if errors.Is(err, shared.ErrConflict) {
		writeJSON(w, http.StatusBadRequest, map[string]any{"error": err.Error()})
		return
	}
	writeDomainError(w, err)
}

// saveImage stores the picture sent with a node and answers its compatNode.
func (s *Server) saveImage(ctx context.Context, n catalog.ProviderNode, b nodeBody, image []byte) (map[string]any, error) {
	out := compatNode(n)
	if s.Nodes.Images == nil {
		return out, nil
	}
	if b.Image != nil {
		if err := s.Nodes.Images.SetImage(ctx, n.ID, image); err != nil {
			return nil, err
		}
	}
	ids, err := s.Nodes.Images.ImageIDs(ctx)
	out["hasImage"] = ids[n.ID]
	return out, err
}

func (b nodeBody) image() ([]byte, error) {
	if b.Image == nil {
		return nil, nil
	}
	return parseImage(*b.Image)
}

func (s *Server) registerNodesCompat(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/provider-nodes", func(w http.ResponseWriter, r *http.Request) {
		ns, err := s.Nodes.List(r.Context())
		if err != nil {
			writeJSON(w, http.StatusInternalServerError, map[string]any{"error": "Failed to fetch provider nodes"})
			return
		}
		images := map[string]bool{}
		if s.Nodes.Images != nil {
			if images, err = s.Nodes.Images.ImageIDs(r.Context()); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		out := make([]map[string]any, 0, len(ns))
		for _, n := range ns {
			m := compatNode(n)
			m["hasImage"] = images[n.ID]
			out = append(out, m)
		}
		writeJSON(w, http.StatusOK, map[string]any{"nodes": out})
	})

	mux.HandleFunc("POST /api/provider-nodes", func(w http.ResponseWriter, r *http.Request) {
		var b nodeBody
		if err := decode(r, &b); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		// 9router requires a name; 9FlowGo defaults it to the prefix.
		if strings.TrimSpace(b.Prefix) == "" {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Prefix is required"})
			return
		}
		f, err := nodeFormat(b.Type, b.APIType)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		image, err := b.image()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		idPrefix := ""
		if b.Type == "custom-embedding" {
			idPrefix = catalog.EmbeddingNodePrefix
		}
		n, err := s.Nodes.Create(r.Context(), management.NodeInput{IDPrefix: idPrefix, Prefix: strings.TrimSpace(b.Prefix),
			Name: strings.TrimSpace(b.Name), Format: f, BaseURL: nodeBaseURL(f, b.BaseURL)})
		if err != nil {
			writeNodeError(w, err)
			return
		}
		node, err := s.saveImage(r.Context(), n, b, image)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusCreated, map[string]any{"node": node})
	})

	mux.HandleFunc("PUT /api/provider-nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		n, ok, err := s.findNode(r, r.PathValue("id"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Provider node not found"})
			return
		}
		var b nodeBody
		if err := decode(r, &b); err != nil {
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Invalid JSON body"})
			return
		}
		switch {
		case strings.TrimSpace(b.Name) == "":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Name is required"})
			return
		case strings.TrimSpace(b.Prefix) == "":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Prefix is required"})
			return
		case strings.TrimSpace(b.BaseURL) == "":
			writeJSON(w, http.StatusBadRequest, map[string]any{"error": "Base URL is required"})
			return
		}
		image, err := b.image()
		if err != nil {
			writeDomainError(w, err)
			return
		}
		// The node type does not change on update (9router).
		f := n.Format
		if f != shared.FormatClaude && !n.Embedding() {
			if f, err = nodeFormat(nodeType(n), b.APIType); err != nil {
				writeDomainError(w, err)
				return
			}
		}
		up, err := s.Nodes.Update(r.Context(), n.ID, management.NodeInput{Prefix: strings.TrimSpace(b.Prefix),
			Name: strings.TrimSpace(b.Name), Format: f, BaseURL: nodeBaseURL(f, b.BaseURL)})
		if err != nil {
			writeNodeError(w, err)
			return
		}
		node, err := s.saveImage(r.Context(), up, b, image)
		if err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"node": node})
	})

	mux.HandleFunc("DELETE /api/provider-nodes/{id}", func(w http.ResponseWriter, r *http.Request) {
		n, ok, err := s.findNode(r, r.PathValue("id"))
		if err != nil {
			writeDomainError(w, err)
			return
		}
		if !ok {
			writeJSON(w, http.StatusNotFound, map[string]any{"error": "Provider node not found"})
			return
		}
		if err := s.Nodes.DeleteWithConnections(r.Context(), n.ID); err != nil {
			writeDomainError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"success": true})
	})
}
