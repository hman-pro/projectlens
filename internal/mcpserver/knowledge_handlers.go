package mcpserver

import (
	"context"
	"encoding/json"
	"fmt"
	"hash/fnv"
	"log"
	"sort"
	"strings"
	"time"

	"github.com/mark3labs/mcp-go/mcp"
	"github.com/pgvector/pgvector-go"

	"github.com/hman-pro/projectlens/internal/retrieval"
	"github.com/hman-pro/projectlens/internal/storage"
	"github.com/hman-pro/projectlens/internal/workspace"
)

// maxKnowledgeBodyChars caps the body length fed to the embedder. Matches the
// project-wide oversized-chunk truncation convention.
const maxKnowledgeBodyChars = 30000

// knowledgeEmbedModelVersion is the model_version tag stored alongside
// synchronously-written knowledge embeddings.
const knowledgeEmbedModelVersion = "embedding-model"

// knowledgeDedupWindow is the look-back used by save_knowledge to absorb
// duplicate retries. 60s is short enough that intentional re-saves (delete
// + recreate, content refinement minutes later) still create new entries,
// and long enough to swallow rapid retry storms from agents reacting to
// embed/anchor diagnostics.
const knowledgeDedupWindow = 60 * time.Second

// Knowledge scopes (FR-023).
const (
	scopeRepo      = "repo"
	scopeWorkspace = "workspace"
)

// knowledgeAnchor is one anchors[] item of save_knowledge. Repo is the
// member it resolves in; empty means the default (the entry's repo, else
// home).
type knowledgeAnchor struct {
	storage.AnchorRequest
	Repo string
}

// saveKnowledgeArgs are save_knowledge's parsed arguments.
type saveKnowledgeArgs struct {
	entry   storage.KnowledgeEntry
	anchors []knowledgeAnchor
	scope   string // scopeRepo or scopeWorkspace
	repo    string // the repo argument, as given
}

// parseSaveKnowledge reads save_knowledge's arguments; a non-nil result is
// the tool error for a missing or invalid one.
func parseSaveKnowledge(req mcp.CallToolRequest) (saveKnowledgeArgs, *mcp.CallToolResult) {
	var a saveKnowledgeArgs
	for _, arg := range []string{"category", "title", "body"} {
		if _, err := req.RequireString(arg); err != nil {
			return a, mcp.NewToolResultError("save_knowledge: " + arg + " required")
		}
	}
	a.entry.Category = req.GetString("category", "")
	a.entry.Title = req.GetString("title", "")
	a.entry.Body = req.GetString("body", "")
	a.entry.Source = req.GetString("source", "agent")
	if sessionID := req.GetString("session_id", ""); sessionID != "" {
		a.entry.SessionID = &sessionID
	}
	if arr, ok := req.GetArguments()["tags"].([]any); ok {
		for _, v := range arr {
			if str, ok := v.(string); ok {
				a.entry.Tags = append(a.entry.Tags, str)
			}
		}
	}
	if arr, ok := req.GetArguments()["anchors"].([]any); ok {
		for _, v := range arr {
			m, ok := v.(map[string]any)
			if !ok {
				continue
			}
			t, _ := m["type"].(string)
			r, _ := m["ref"].(string)
			if t == "" || r == "" {
				continue
			}
			repo, _ := m["repo"].(string)
			a.anchors = append(a.anchors, knowledgeAnchor{AnchorRequest: storage.AnchorRequest{Type: t, Ref: r}, Repo: repo})
		}
	}
	switch a.scope = req.GetString("scope", scopeRepo); a.scope {
	case scopeRepo, scopeWorkspace:
	default:
		return a, mcp.NewToolResultError(fmt.Sprintf("save_knowledge: scope must be %q or %q, got %q", scopeRepo, scopeWorkspace, a.scope))
	}
	a.repo = req.GetString("repo", "")
	if a.repo == "*" {
		return a, mcp.NewToolResultError(`save_knowledge: repo "*" is not allowed; name one member`)
	}
	return a, nil
}

// handleSaveKnowledge saves a repo-scoped entry in its member, or a
// workspace entry in the catalog (FR-023, FR-024, research R11).
func (w *Workspace) handleSaveKnowledge(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	a, errResult := parseSaveKnowledge(req)
	if errResult != nil {
		return errResult, nil
	}
	if a.scope == scopeWorkspace {
		return w.saveWorkspaceKnowledge(ctx, a, home), nil
	}
	return w.saveRepoKnowledge(ctx, a, home), nil
}

// saveRepoKnowledge writes the entry to its owning member, whose anchors
// become knowledge_about edges there, exactly as before workspaces.
func (w *Workspace) saveRepoKnowledge(ctx context.Context, a saveKnowledgeArgs, home string) *mcp.CallToolResult {
	res, err := w.resolve(ctx, home, a.repo)
	if err != nil {
		return mcp.NewToolResultError(err.Error())
	}
	if !res.single {
		return mcp.NewToolResultError(fmt.Sprintf("save_knowledge: name the owning member with repo (members: %s), or save with scope workspace", strings.Join(w.order, ", ")))
	}
	m := res.targets[0]
	repos := map[string]bool{m.slug: true}
	for _, an := range a.anchors {
		if an.Repo != "" {
			repos[an.Repo] = true
		}
	}
	if len(repos) > 1 {
		span := make([]string, 0, len(repos))
		for r := range repos {
			span = append(span, r)
		}
		sort.Strings(span)
		return mcp.NewToolResultError(fmt.Sprintf("save_knowledge: anchors span repos %s: save with scope workspace", strings.Join(span, ", ")))
	}
	if why := unavailable(m); why != "" {
		return mcp.NewToolResultError(why)
	}
	anchors := make([]storage.AnchorRequest, 0, len(a.anchors))
	for _, an := range a.anchors {
		anchors = append(anchors, an.AnchorRequest)
	}
	p, errResult := m.store().persist(ctx, &a.entry, func(ctx context.Context) (anchorWriter, error) {
		resolutions, err := m.db.ResolveKnowledgeAnchors(ctx, anchors)
		if err != nil {
			return nil, err
		}
		return func(ctx context.Context, tx *storage.KnowledgeTx, id int64) ([]storage.AnchorResolution, error) {
			return resolutions, tx.InsertAnchorEdges(ctx, id, resolutions)
		}, nil
	})
	if errResult != nil {
		return errResult
	}
	p.Repo, p.KnowledgeScope = m.slug, scopeRepo
	out, _ := json.Marshal(p)
	return mcp.NewToolResultStructured(p, string(out))
}

// saveWorkspaceKnowledge writes the entry to the catalog. Each anchor is
// resolved in its member and stored in knowledge_member_anchors.
func (w *Workspace) saveWorkspaceKnowledge(ctx context.Context, a saveKnowledgeArgs, home string) *mcp.CallToolResult {
	if w.catalog == nil {
		return mcp.NewToolResultError("save_knowledge: scope workspace needs the workspace catalog, which this server has not opened")
	}
	defaultRepo := home
	if a.repo != "" {
		// Validate the default member like any repo argument.
		if _, err := w.resolve(ctx, home, a.repo); err != nil {
			return mcp.NewToolResultError(err.Error())
		}
		defaultRepo = a.repo
	}
	p, errResult := w.catalogStore().persist(ctx, &a.entry, func(ctx context.Context) (anchorWriter, error) {
		return w.resolveMemberAnchors(ctx, a.anchors, defaultRepo), nil
	})
	if errResult != nil {
		return errResult
	}
	p.KnowledgeScope = scopeWorkspace
	out, _ := json.Marshal(p)
	return mcp.NewToolResultStructured(p, string(out))
}

// resolveMemberAnchors resolves each anchor in its member (its repo, else
// defaultRepo) and returns the writer that stores the resolved ones in the
// catalog's knowledge_member_anchors inside the save's transaction. An anchor
// whose member is unknown, unavailable or lacks the target, or whose write
// fails, is reported unresolved with a reason naming it; the writer's error
// is always nil, so a bad anchor never fails the save.
func (w *Workspace) resolveMemberAnchors(ctx context.Context, anchors []knowledgeAnchor, defaultRepo string) anchorWriter {
	out := make([]storage.AnchorResolution, 0, len(anchors))
	refs := make([]storage.MemberAnchor, len(anchors)) // the row to store for each resolved anchor
	why := map[string]string{}                         // member slug -> eligibility, computed once per member
	for i, an := range anchors {
		res := storage.AnchorResolution{Anchor: an.AnchorRequest}
		repo := an.Repo
		if repo == "" {
			repo = defaultRepo
		}
		m := w.members[repo]
		if m != nil {
			if _, ok := why[repo]; !ok {
				why[repo] = m.eligibility(ctx, false)
			}
		}
		switch {
		case repo == "":
			res.Reason = "no repo: set anchors[].repo or repo"
		case m == nil:
			res.Reason = fmt.Sprintf("unknown repo %q", repo)
		case why[repo] != "":
			res.Reason = fmt.Sprintf("repo %q is %s", repo, why[repo])
		default:
			ref, ok, reason, err := m.db.ResolveAnchorRef(ctx, an.AnchorRequest)
			switch {
			case err != nil:
				res.Reason = fmt.Sprintf("error in %s: %v", repo, err)
			case !ok:
				res.Reason = reason + " in " + repo
			default:
				res.Resolved = true
				refs[i] = storage.MemberAnchor{Repo: repo, AnchorType: an.Type, Ref: ref, RawRef: an.Ref}
			}
		}
		out = append(out, res)
	}
	return func(ctx context.Context, tx *storage.KnowledgeTx, knowledgeID int64) ([]storage.AnchorResolution, error) {
		for i := range out {
			if !out[i].Resolved {
				continue
			}
			row := refs[i]
			row.KnowledgeID = knowledgeID
			// A failed anchor write is reported on that anchor, not as a
			// failed save; the savepoint keeps the transaction usable.
			if err := tx.InsertMemberAnchor(ctx, row); err != nil {
				out[i].Resolved = false
				out[i].Reason = fmt.Sprintf("error storing anchor for %s: %v", row.Repo, err)
			}
		}
		return out, nil
	}
}

// knowledgeStore is one schema's knowledge tables (a member's, or the
// catalog's for workspace entries) and the router that embeds into them.
type knowledgeStore struct {
	db     *storage.DB
	router *retrieval.Router
}

func (m *member) store() knowledgeStore { return knowledgeStore{db: m.db, router: m.router} }

// catalogStore is the catalog's knowledge store; the catalog must be set.
func (w *Workspace) catalogStore() knowledgeStore {
	return knowledgeStore{db: w.catalog, router: retrieval.NewRouter(w.catalog, w.embedder)}
}

// anchorWriter stores a save's resolved anchors for the entry inside the
// save's transaction and reports each one.
type anchorWriter func(ctx context.Context, tx *storage.KnowledgeTx, knowledgeID int64) ([]storage.AnchorResolution, error)

// anchorResolver resolves a save's anchors before the transaction begins and
// returns the writer for them. Resolution reads member pools; doing it first
// means the transaction never waits on another pooled connection.
type anchorResolver func(ctx context.Context) (anchorWriter, error)

// persist validates and saves entry with its anchors: resolve the anchors,
// then one transaction on one connection (advisory lock, dedup against a
// recent identical save, insert, anchor writes), then a synchronous embed
// after commit. The payload's Repo and KnowledgeScope are left to the caller;
// a non-nil result is the tool error.
func (s knowledgeStore) persist(ctx context.Context, entry *storage.KnowledgeEntry, resolve anchorResolver) (SaveKnowledgePayload, *mcp.CallToolResult) {
	fail := func(format string, args ...any) (SaveKnowledgePayload, *mcp.CallToolResult) {
		return SaveKnowledgePayload{}, mcp.NewToolResultError(fmt.Sprintf(format, args...))
	}
	// Validate before any DB work so a malformed retry (e.g. bad category
	// with otherwise identical fields) surfaces the validation error
	// instead of getting absorbed by the dedup short-circuit.
	if err := entry.Validate(); err != nil {
		return fail("save_knowledge: %v", err)
	}
	source, title, body, category := entry.Source, entry.Title, entry.Body, entry.Category

	anchors, err := resolve(ctx)
	if err != nil {
		return fail("save_knowledge: anchors: %v", err)
	}

	// Serialize the dedup check + insert against concurrent identical
	// retries with a transaction-scoped advisory lock keyed on a 64-bit hash
	// of (source, title, body, category). The second of two parallel
	// identical saves waits for the first to commit, then its dedup check
	// sees the first's row and short-circuits. Every statement of the unit
	// runs on the transaction's one connection, so a save never holds a
	// connection while waiting for another from the same small pool. The
	// lock drops at commit, before the (slow) embed call.
	tx, err := s.db.BeginKnowledgeTx(ctx, dedupLockKey(source, title, body, category))
	if err != nil {
		return fail("save_knowledge: %v", err)
	}
	defer tx.Rollback(ctx)

	// Dedup fast path. Lookup failures fall through to insert so a
	// transient DB hiccup never silently drops a knowledge write (the lookup
	// runs in a savepoint, so its failure leaves the transaction usable).
	if existingID, err := tx.FindRecentDuplicate(
		ctx, source, title, body, category, knowledgeDedupWindow,
	); err != nil {
		log.Printf("save_knowledge: dedup lookup failed: %v", err)
	} else if existingID != 0 {
		return s.respondDedup(ctx, tx, existingID, anchors)
	}

	entryID, chunkID, err := tx.InsertEntry(ctx, entry)
	if err != nil {
		return fail("save_knowledge: %v", err)
	}
	resolutions, err := anchors(ctx, tx, entryID)
	if err != nil {
		return fail("save_knowledge: anchors: %v", err)
	}
	if err := tx.Commit(ctx); err != nil {
		return fail("save_knowledge: %v", err)
	}

	// Embed synchronously so the entry is immediately query-searchable.
	// Failures here are non-fatal: the entry is still persisted and can be
	// embedded later by `index-embed`. Surface the state via Embedded.
	embedded := s.embedKnowledgeChunk(ctx, chunkID, title, body)

	payload := SaveKnowledgePayload{ID: entryID, Embedded: embedded}
	fillAnchorResults(&payload, resolutions)
	return payload, nil
}

// respondDedup builds the dedup short-circuit response. The original
// entry's true embedding state is reported (not optimistically true), so
// agents see embedded:false when the original save was not embedded and
// can still defer to `index-embed` for semantic availability. New anchors
// are resolved and inserted because the anchor writes are idempotent (the
// edges unique constraint, or knowledge_member_anchors' primary key) — this
// lets a retry with corrected anchors attach them to the original entry
// without producing a duplicate row.
func (s knowledgeStore) respondDedup(ctx context.Context, tx *storage.KnowledgeTx, existingID int64, anchors anchorWriter) (SaveKnowledgePayload, *mcp.CallToolResult) {
	resolutions, err := anchors(ctx, tx, existingID)
	if err != nil {
		return SaveKnowledgePayload{}, mcp.NewToolResultError(fmt.Sprintf("save_knowledge: dedup anchors: %v", err))
	}
	if err := tx.Commit(ctx); err != nil {
		return SaveKnowledgePayload{}, mcp.NewToolResultError(fmt.Sprintf("save_knowledge: dedup anchors: %v", err))
	}
	// After commit, so the check uses a fresh pooled connection.
	embedded, err := s.db.IsKnowledgeEntryEmbedded(ctx, existingID)
	if err != nil {
		// Lookup failure is not fatal — fall back to false rather than
		// reporting a misleading true; agents treat false as "lexical /
		// anchor search work, semantic lags by one indexer pass".
		log.Printf("save_knowledge: dedup embedded check failed (id=%d): %v", existingID, err)
		embedded = false
	}
	payload := SaveKnowledgePayload{ID: existingID, Embedded: embedded, Deduped: true}
	fillAnchorResults(&payload, resolutions)
	return payload, nil
}

// dedupLockKey hashes the dedup tuple to a Postgres advisory-lock key.
// FNV-64a is non-cryptographic but has acceptable distribution for this
// purpose — a hash collision only causes spurious blocking between unrelated
// concurrent save_knowledge calls, never an incorrect dedup result.
func dedupLockKey(source, title, body, category string) int64 {
	h := fnv.New64a()
	for _, s := range []string{source, title, body, category} {
		h.Write([]byte(s))
		h.Write([]byte{0})
	}
	return int64(h.Sum64())
}

// fillAnchorResults projects storage anchor resolutions onto the response
// payload. Unresolved anchors carry their resolver-supplied reason so the
// agent can distinguish "not found" from "ambiguous, use SCIP id".
func fillAnchorResults(p *SaveKnowledgePayload, resolutions []storage.AnchorResolution) {
	for _, r := range resolutions {
		if r.Resolved {
			p.AnchorsResolved++
			continue
		}
		s := fmt.Sprintf("%s:%s", r.Anchor.Type, r.Anchor.Ref)
		if r.Reason != "" {
			s += " (" + r.Reason + ")"
		}
		p.AnchorsUnresolved = append(p.AnchorsUnresolved, s)
	}
}

// embedKnowledgeChunk embeds the title+body via the store's embedder and
// upserts an embeddings row keyed by chunkID. Returns true only when both the
// embed call and the DB upsert succeed. The chunk content mirrors what
// InsertKnowledgeEntry wrote (title + "\n\n" + body) so the embedding matches
// what `index-embed` would produce on a later pass.
func (s knowledgeStore) embedKnowledgeChunk(ctx context.Context, chunkID int64, title, body string) bool {
	if s.router == nil {
		return false
	}
	content := title + "\n\n" + body
	if len(content) > maxKnowledgeBodyChars {
		content = content[:maxKnowledgeBodyChars]
	}
	vec, err := s.router.EmbedQuery(ctx, content)
	if err != nil {
		// Covers both "no embedder configured" and live embedder failures.
		log.Printf("save_knowledge: embed skipped (chunk=%d): %v", chunkID, err)
		return false
	}
	rec := &storage.EmbeddingRecord{
		ChunkID:      chunkID,
		ModelVersion: knowledgeEmbedModelVersion,
		Embedding:    pgvector.NewHalfVector(vec),
	}
	if err := s.db.UpsertEmbedding(ctx, rec); err != nil {
		log.Printf("save_knowledge: upsert embedding failed (chunk=%d): %v", chunkID, err)
		return false
	}
	return true
}

// workspaceListKey is the catalog's list key in the R8 merge. It sorts after
// every member slug, so workspace entries rank after member entries of equal
// score; it never appears in scope counts.
const workspaceListKey = "\xff"

// knowledgeQuery is one search_knowledge request, after the query is
// embedded once for every member and the catalog (research R10).
type knowledgeQuery struct {
	vec      []float32 // nil: no vector path
	category string
	anchor   *storage.AnchorRequest // nil: no anchor path
	limit    int
}

// handleSearchKnowledge searches the resolved members and the workspace
// entries in the catalog, merged by score (FR-025, research R8, R11).
func (w *Workspace) handleSearchKnowledge(ctx context.Context, req mcp.CallToolRequest, home string) (*mcp.CallToolResult, error) {
	query := req.GetString("query", "")
	anchorType := req.GetString("anchor_type", "")
	anchorRef := req.GetString("anchor_ref", "")
	if query == "" && anchorType == "" {
		return mcp.NewToolResultError("search_knowledge: provide query and/or anchor"), nil
	}
	res, err := w.resolve(ctx, home, req.GetString("repo", ""))
	if err != nil {
		return mcp.NewToolResultError(err.Error()), nil
	}
	q := knowledgeQuery{category: req.GetString("category", ""), limit: req.GetInt("limit", 10)}
	if q.limit <= 0 {
		q.limit = 10
	}
	if anchorType != "" && anchorRef != "" {
		q.anchor = &storage.AnchorRequest{Type: anchorType, Ref: anchorRef}
	}
	if query != "" {
		vec, err := retrieval.NewRouter(nil, w.embedder).EmbedQuery(ctx, query)
		if err != nil {
			return mcp.NewToolResultError(fmt.Sprintf("search_knowledge: embed: %v", err)), nil
		}
		q.vec = vec
	}

	// Knowledge can exist before a member is indexed, so only missing and
	// not-ready members are skipped.
	outs := fanOutEligible(ctx, res.targets,
		func(ctx context.Context, m *member) string { return m.eligibility(ctx, false) },
		func(ctx context.Context, m *member) ([]KnowledgeHit, error) { return m.knowledgeHits(ctx, q) })
	if r := singleFailure(res, outs); r != nil {
		return r, nil
	}
	var lists []memberList[KnowledgeHit]
	for _, o := range outs {
		if o.reason == "" {
			lists = append(lists, memberList[KnowledgeHit]{repo: o.repo, items: o.val})
		}
	}
	skipped := skippedOf(outs)
	if w.catalog != nil {
		hits, err := w.workspaceKnowledgeHits(ctx, res.targets, q)
		switch {
		case err == nil:
			lists = append(lists, memberList[KnowledgeHit]{repo: workspaceListKey, items: hits})
		case len(lists) == 0:
			// Nothing else answered: the catalog failure is the answer.
			return mcp.NewToolResultError(fmt.Sprintf("search_knowledge: workspace knowledge: %v", err)), nil
		default:
			// Keep the member hits and report the catalog like a skipped
			// member (FR-020); the label is a reserved slug.
			skipped = append(skipped, SkippedMember{Repo: workspace.KnowledgeScopeLabel, Reason: "error: " + err.Error()})
		}
	}
	hits, counts, truncated := mergeScored(lists, home, func(h KnowledgeHit) float64 { return h.Score }, q.limit)
	delete(counts, workspaceListKey)

	payload := SearchKnowledgePayload{Query: query, Total: len(hits), Entries: hits,
		Scope: scopeFor(res, counts, skipped, truncated)}
	if res.single {
		payload.Repo = res.targets[0].slug
	}
	return mcp.NewToolResultStructured(payload, renderKnowledgeHits(hits)+scopeNote(payload.Scope)), nil
}

// renderKnowledgeHits is search_knowledge's text: one block per hit, labelled
// with its member or "workspace".
func renderKnowledgeHits(hits []KnowledgeHit) string {
	if len(hits) == 0 {
		return "No matching knowledge entries.\n"
	}
	var b strings.Builder
	for _, h := range hits {
		where := h.Repo
		if h.KnowledgeScope == scopeWorkspace {
			where = workspace.KnowledgeScopeLabel
		}
		fmt.Fprintf(&b, "[%s] (#%d, %s, score=%.2f) [%s]\n%s\n%s\n\n",
			h.MatchedVia, h.ID, h.Category, h.Score, where, h.Title, h.Body)
	}
	return b.String()
}

// knowledgeHits searches this member's own entries.
func (m *member) knowledgeHits(ctx context.Context, q knowledgeQuery) ([]KnowledgeHit, error) {
	var vecHits []storage.KnowledgeSearchHit
	if q.vec != nil {
		var err error
		if vecHits, err = m.db.SearchKnowledgeByVector(ctx, q.vec, q.category, q.limit); err != nil {
			return nil, fmt.Errorf("search_knowledge: vector: %w", err)
		}
	}
	var anchored []storage.KnowledgeEntry
	if q.anchor != nil {
		var err error
		if anchored, err = m.db.KnowledgeForAnchor(ctx, *q.anchor, q.limit); err != nil {
			return nil, fmt.Errorf("search_knowledge: anchor: %w", err)
		}
	}
	return combineKnowledgeHits(vecHits, anchored, q.limit, m.slug, scopeRepo), nil
}

// workspaceKnowledgeHits searches the catalog's workspace entries: vector
// search there, plus the member anchors of the targets. An anchor query is
// resolved in each target member first and matches the canonical or the raw
// ref (research R11); a member that cannot resolve it matches the raw ref.
func (w *Workspace) workspaceKnowledgeHits(ctx context.Context, targets []*member, q knowledgeQuery) ([]KnowledgeHit, error) {
	var vecHits []storage.KnowledgeSearchHit
	if q.vec != nil {
		var err error
		if vecHits, err = w.catalog.SearchKnowledgeByVector(ctx, q.vec, q.category, q.limit); err != nil {
			return nil, fmt.Errorf("vector: %w", err)
		}
	}
	var anchored []storage.KnowledgeEntry
	if q.anchor != nil {
		seen := map[int64]bool{}
		var anchoredIDs []int64
		for _, m := range targets {
			refs := []string{q.anchor.Ref}
			if m.eligibility(ctx, false) == "" {
				ref, ok, _, err := m.db.ResolveAnchorRef(ctx, *q.anchor)
				if err != nil {
					log.Printf("search_knowledge: resolve %s:%s in %s: %v", q.anchor.Type, q.anchor.Ref, m.slug, err)
				} else if ok && ref != q.anchor.Ref {
					refs = []string{ref, q.anchor.Ref}
				}
			}
			for _, ref := range refs {
				ids, err := w.catalog.KnowledgeIDsForMemberAnchor(ctx, m.slug, q.anchor.Type, ref, q.limit)
				if err != nil {
					return nil, fmt.Errorf("anchor: %w", err)
				}
				for _, id := range ids {
					if !seen[id] {
						seen[id] = true
						anchoredIDs = append(anchoredIDs, id)
					}
				}
			}
		}
		var err error
		if anchored, err = w.catalog.GetKnowledgeEntries(ctx, anchoredIDs); err != nil {
			return nil, fmt.Errorf("anchor: %w", err)
		}
	}
	return combineKnowledgeHits(vecHits, anchored, q.limit, "", scopeWorkspace), nil
}

// combineKnowledgeHits joins one store's vector and anchor results by entry
// id: an anchor-only hit scores 1.0, and an entry found both ways is
// "both" with its vector score plus 0.1. The result is sorted by score
// (ties keep vector order, then anchor order) and capped at limit.
func combineKnowledgeHits(vecHits []storage.KnowledgeSearchHit, anchored []storage.KnowledgeEntry, limit int, repo, scope string) []KnowledgeHit {
	var out []KnowledgeHit
	byID := map[int64]int{}
	hit := func(e storage.KnowledgeEntry, score float64, via string) KnowledgeHit {
		return KnowledgeHit{
			Repo: repo, KnowledgeScope: scope, ID: e.ID, Category: e.Category, Title: e.Title,
			Body: e.Body, Tags: e.Tags, Score: score, MatchedVia: via,
		}
	}
	for _, h := range vecHits {
		byID[h.Entry.ID] = len(out)
		out = append(out, hit(h.Entry, float64(h.Score), "vector"))
	}
	for _, e := range anchored {
		if i, ok := byID[e.ID]; ok {
			out[i].MatchedVia = "both"
			out[i].Score += 0.1
			continue
		}
		byID[e.ID] = len(out)
		out = append(out, hit(e, 1.0, "anchor"))
	}
	sort.SliceStable(out, func(i, j int) bool { return out[i].Score > out[j].Score })
	if len(out) > limit {
		out = out[:limit]
	}
	return out
}
