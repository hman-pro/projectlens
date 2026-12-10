package httplink

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"

	"github.com/hman-pro/projectlens/internal/httpeval"
)

var (
	ErrCannotConnect = errors.New("cannot connect")
	ErrModelNotFound = errors.New("model not found")
)

// ModelDigest asks GET <endpoint>/api/tags and returns the digest of model
// (exact name match; a name without a tag also matches "<name>:latest").
func ModelDigest(ctx context.Context, hc *http.Client, endpoint, model string) (string, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, strings.TrimRight(endpoint, "/")+"/api/tags", nil)
	if err != nil {
		return "", fmt.Errorf("model tags request: %w", err)
	}
	resp, err := hc.Do(req)
	if err != nil {
		return "", fmt.Errorf("model tags: %w: %w", ErrCannotConnect, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return "", fmt.Errorf("model tags: status %d: %w", resp.StatusCode, ErrCannotConnect)
	}
	var body struct {
		Models []struct{ Name, Model, Digest string } `json:"models"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, httpeval.MaxReplyBytes)).Decode(&body); err != nil {
		return "", fmt.Errorf("model tags: decode: %w", ErrCannotConnect)
	}
	want := model
	if !strings.Contains(model, ":") {
		want = model + ":latest"
	}
	for _, m := range body.Models {
		if m.Name == want || m.Model == want {
			return m.Digest, nil
		}
	}
	return "", fmt.Errorf("model %q: %w", model, ErrModelNotFound)
}
