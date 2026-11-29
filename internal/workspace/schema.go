package workspace

import (
	"fmt"
	"regexp"
	"strings"

	"github.com/hman-pro/projectlens/internal/projects"
)

// MaxSchemaBytes is Postgres's identifier length limit.
const MaxSchemaBytes = 63

// ReservedRepoSlug would collide with the /{ws}/mcp endpoint.
const ReservedRepoSlug = "mcp"

// HomeScopeLabel is what an MCP scope report's requested field says for the
// home member, so it cannot be a member slug.
const HomeScopeLabel = "home"

// KnowledgeScopeLabel names workspace-wide knowledge where a member slug
// would go (an MCP scope report's skipped entries, hit labels), so it cannot
// be a member slug.
const KnowledgeScopeLabel = "workspace"

var unsafeSlugChars = regexp.MustCompile(`[^a-z0-9_-]`)

// schemaPart maps a slug to its schema-name form: "-" becomes "_".
func schemaPart(slug string) string { return strings.ReplaceAll(slug, "-", "_") }

// CatalogSchemaName is the derived catalog schema, ws_<w> (research R2).
func CatalogSchemaName(workspaceSlug string) string { return "ws_" + schemaPart(workspaceSlug) }

// MemberSchemaName is the derived member schema, ws_<w>__<r> (research R2).
func MemberSchemaName(workspaceSlug, repoSlug string) string {
	return "ws_" + schemaPart(workspaceSlug) + "__" + schemaPart(repoSlug)
}

// CatalogSchema is the workspace's catalog schema: the explicit storage_schema
// when set, else the derived name.
func (w *Workspace) CatalogSchema() string {
	if w.StorageSchema != "" {
		return w.StorageSchema
	}
	return CatalogSchemaName(w.Slug)
}

// CheckSchemaName validates a schema name: a safe, non-reserved Postgres
// identifier of at most 63 bytes. The error suggests an explicit
// `storage_schema:` for a name that is too long.
func CheckSchemaName(name string) error {
	if err := projects.ValidateStorageSchema(name); err != nil {
		return err
	}
	if len(name) > MaxSchemaBytes {
		return fmt.Errorf("schema name %q is %d bytes, over the %d-byte Postgres limit: set `storage_schema:` explicitly",
			name, len(name), MaxSchemaBytes)
	}
	return nil
}

// CheckWorkspaceSlug validates a workspace slug. The "__" check runs on the
// schema form, where "-" becomes "_", so "a--b" and "a-_b" are refused too:
// "__" separates the workspace from the repo in ws_<w>__<r>.
func CheckWorkspaceSlug(slug string) error {
	if err := projects.ValidateSlug(slug); err != nil {
		return err
	}
	if strings.Contains(schemaPart(slug), "__") {
		return fmt.Errorf("invalid slug %q: must not contain \"__\" (with \"-\" read as \"_\")", slug)
	}
	return nil
}

// CheckRepoSlug validates a repository slug: a workspace slug that is also
// not one of the reserved "mcp", "workspace" and "home".
func CheckRepoSlug(slug string) error {
	if err := CheckWorkspaceSlug(slug); err != nil {
		return err
	}
	switch slug {
	case ReservedRepoSlug:
		return fmt.Errorf("slug %q is reserved (it would collide with the /{workspace}/mcp endpoint)", slug)
	case KnowledgeScopeLabel:
		return fmt.Errorf("slug %q is reserved (it labels workspace-wide knowledge)", slug)
	case HomeScopeLabel:
		return fmt.Errorf("slug %q is reserved (it labels the home member in scope reports)", slug)
	}
	return nil
}

// SanitizeSlug derives a default repository slug from a directory name:
// lowercase, characters outside [a-z0-9_-] become "-", and leading and
// trailing "-" and "_" are trimmed. An empty or invalid result is an error
// that asks for an explicit slug.
func SanitizeSlug(name string) (string, error) {
	s := unsafeSlugChars.ReplaceAllString(strings.ToLower(name), "-")
	s = strings.Trim(s, "-_")
	if s == "" {
		return "", fmt.Errorf("cannot derive a slug from directory name %q: set `slug:` explicitly", name)
	}
	if err := CheckRepoSlug(s); err != nil {
		return "", fmt.Errorf("directory name %q gives %w: set `slug:` explicitly", name, err)
	}
	return s, nil
}
