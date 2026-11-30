package mcpserver

import (
	"context"

	"github.com/hman-pro/projectlens/internal/indexstate"
	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
)

// member is one workspace member as the MCP tools see it: what a
// per-project server held before workspaces (research R6). Its tool methods
// answer from this member only and set repo on every payload and hit.
type member struct {
	slug      string
	schema    string
	repoPath  string
	db        *storage.DB
	router    *retrieval.Router
	inspector indexstate.Inspector
	// notReady is "missing" or "not_ready: <reason>"; db is nil then.
	notReady string
	// indexed reports whether the member has a completed code run. It is
	// db.HasCompletedCodeRun for a real member; tests stub it.
	indexed func(context.Context) (bool, error)
}

// MemberParts is what a Workspace needs to serve one member. DB is nil for
// a member that is missing or not ready; NotReady then says why.
type MemberParts struct {
	Slug          string
	StorageSchema string
	RepoPath      string
	DB            *storage.DB
	NotReady      string
	Summarizer    SummarizerProber // optional
}

// newMember builds a member. embedder is the workspace's shared (memoized)
// query embedder and may be nil.
func newMember(p MemberParts, embedder retrieval.QueryEmbedder) *member {
	m := &member{
		slug:     p.Slug,
		schema:   p.StorageSchema,
		repoPath: p.RepoPath,
		db:       p.DB,
		notReady: p.NotReady,
	}
	m.router = retrieval.NewRouter(p.DB, embedder)
	di := &indexstate.DefaultInspector{RepoPath: p.RepoPath, Embedder: m.router}
	if p.Summarizer != nil {
		di.Summarizer = p.Summarizer
	}
	m.inspector = di
	if p.DB != nil {
		m.indexed = p.DB.HasCompletedCodeRun
	}
	return m
}

// eligibility returns why a fan-out must skip this member, or "" when it
// can be queried (research R7, FR-020). requireIndexed adds the
// completed-code-run check.
func (m *member) eligibility(ctx context.Context, requireIndexed bool) string {
	switch {
	case m.notReady == "missing":
		return "missing"
	case m.notReady != "":
		return "not_ready"
	case m.indexed == nil:
		return "not_ready"
	case !requireIndexed:
		return ""
	}
	ok, err := m.indexed(ctx)
	if err != nil {
		return "error: " + err.Error()
	}
	if !ok {
		return "not_indexed"
	}
	return ""
}

// probeProviders queries the configured embedder and summarizer. Order is
// stable: embedder first, then summarizer.
func (m *member) probeProviders(ctx context.Context) []ProviderHealth {
	return m.inspector.ProbeProviders(ctx)
}

// gitHeadAndDirty returns the member's HEAD SHA and whether its working tree
// has uncommitted changes. Empty SHA when git is not reachable.
func (m *member) gitHeadAndDirty(ctx context.Context) (string, bool) {
	if m.inspector == nil {
		return "", false
	}
	gs := m.inspector.GitHeadAndDirty(ctx)
	return gs.Head, gs.Dirty
}
