package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/Jarcem/SEAN/internal/backend"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/ingest"
	"github.com/Jarcem/SEAN/internal/search"
)

type SourceImportInput struct {
	Filename        string
	Data            []byte
	SourceURL       string
	ProjectID       string
	KnowledgeDomain string
	ACLPolicyID     string
	Actor           string
}

func sha256Hex(b []byte) string { h := sha256.Sum256(b); return hex.EncodeToString(h[:]) }

// lookupIPFunc resolves a hostname to candidate IPs. net.DefaultResolver's
// LookupIPAddr has this shape; tests inject deterministic resolvers.
type lookupIPFunc func(ctx context.Context, host string) ([]net.IPAddr, error)

// dialContextFunc dials one already-resolved address. Tests inject a recorder
// dialer to prove the hardened transport connects only to a validated public IP
// literal rather than re-resolving the hostname.
type dialContextFunc func(ctx context.Context, network, addr string) (net.Conn, error)

func defaultSourceDialContext(ctx context.Context, network, addr string) (net.Conn, error) {
	d := &net.Dialer{Timeout: 10 * time.Second, KeepAlive: 30 * time.Second}
	return d.DialContext(ctx, network, addr)
}

// validatePublicSourceURL blocks SSRF: only http(s) to public addresses with no
// embedded credentials and no non-standard port. It resolves hostnames and
// rejects any resolved address that is not globally routable.
func validatePublicSourceURL(ctx context.Context, u *url.URL) error {
	return validatePublicSourceURLWith(ctx, u, net.DefaultResolver.LookupIPAddr)
}

func validatePublicSourceURLWith(ctx context.Context, u *url.URL, lookup lookupIPFunc) error {
	if u.Scheme != "http" && u.Scheme != "https" {
		return errors.New("source_url must use http or https")
	}
	if u.User != nil {
		return errors.New("source_url must not contain userinfo")
	}
	host := u.Hostname()
	if host == "" {
		return errors.New("source_url has empty host")
	}
	if port := u.Port(); port != "" && port != "80" && port != "443" {
		return fmt.Errorf("source_url port %q is not allowed", port)
	}
	_, err := resolvePublicSourceIPs(ctx, lookup, host)
	return err
}

// resolvePublicSourceIPs resolves host (or accepts an IP literal without DNS)
// and rejects the request when any answer is not publicly routable. It returns
// the validated IPs in resolver order so the dialer can pin to them.
func resolvePublicSourceIPs(ctx context.Context, lookup lookupIPFunc, host string) ([]net.IP, error) {
	if ip := net.ParseIP(host); ip != nil {
		if !isPublicIP(ip) {
			return nil, fmt.Errorf("source_url resolves to non-public address %s", ip)
		}
		return []net.IP{ip}, nil
	}
	if lookup == nil {
		lookup = net.DefaultResolver.LookupIPAddr
	}
	ips, err := lookup(ctx, host)
	if err != nil {
		return nil, fmt.Errorf("resolve source_url host: %w", err)
	}
	if len(ips) == 0 {
		return nil, errors.New("source_url host resolved to no addresses")
	}
	out := make([]net.IP, 0, len(ips))
	for _, a := range ips {
		if !isPublicIP(a.IP) {
			return nil, fmt.Errorf("source_url resolves to non-public address %s", a.IP)
		}
		out = append(out, a.IP)
	}
	return out, nil
}

// publicOnlyDialContext returns an http.Transport DialContext that re-resolves
// the hostname at dial time, validates every answer is public and then dials
// the validated IP literal. Because the connection target is an IP literal,
// net.Dialer never performs another lookup: the IP that passed validation is
// exactly the IP connected to, closing the DNS-rebinding window between URL
// validation and the actual connection.
func publicOnlyDialContext(lookup lookupIPFunc, dial dialContextFunc) func(ctx context.Context, network, addr string) (net.Conn, error) {
	if dial == nil {
		dial = defaultSourceDialContext
	}
	return func(ctx context.Context, network, addr string) (net.Conn, error) {
		host, port, err := net.SplitHostPort(addr)
		if err != nil {
			return nil, fmt.Errorf("invalid source dial address %q: %w", addr, err)
		}
		ips, err := resolvePublicSourceIPs(ctx, lookup, host)
		if err != nil {
			return nil, err
		}
		var lastErr error
		for _, ip := range ips {
			// Pin the dial to the validated IP literal; no second DNS lookup.
			conn, err := dial(ctx, network, net.JoinHostPort(ip.String(), port))
			if err == nil {
				return conn, nil
			}
			lastErr = err
		}
		return nil, fmt.Errorf("dial public source %s: %w", host, lastErr)
	}
}

// newPublicSourceTransport builds the hardened download transport. Proxy is
// deliberately nil so HTTP(S)_PROXY environment variables cannot reroute the
// connection past the public-IP dial check.
func newPublicSourceTransport(lookup lookupIPFunc, dial dialContextFunc) *http.Transport {
	return &http.Transport{
		Proxy:                 nil,
		DialContext:           publicOnlyDialContext(lookup, dial),
		ForceAttemptHTTP2:     true,
		MaxIdleConns:          10,
		IdleConnTimeout:       30 * time.Second,
		TLSHandshakeTimeout:   10 * time.Second,
		ExpectContinueTimeout: 1 * time.Second,
	}
}

// sourceCheckRedirect validates every redirect hop with the same public-IP
// policy (and the bounded redirect count) instead of trusting the redirect
// target. The transport's DialContext independently re-validates and pins the
// destination at connect time.
func sourceCheckRedirect(lookup lookupIPFunc) func(req *http.Request, via []*http.Request) error {
	return func(req *http.Request, via []*http.Request) error {
		if len(via) >= 5 {
			return errors.New("too many redirects")
		}
		return validatePublicSourceURLWith(req.Context(), req.URL, lookup)
	}
}

// isPublicIP reports whether ip is globally routable (not loopback, private,
// link-local, multicast, unspecified or otherwise non-global).
func isPublicIP(ip net.IP) bool {
	if ip == nil {
		return false
	}
	return ip.IsGlobalUnicast() && !ip.IsPrivate() && !ip.IsLoopback() && !ip.IsLinkLocalUnicast() && !ip.IsLinkLocalMulticast() && !ip.IsInterfaceLocalMulticast() && !ip.IsMulticast() && !ip.IsUnspecified()
}

func truncateRunes(s string, n int) string {
	if n <= 0 || utf8.RuneCountInString(s) <= n {
		return s
	}
	r := []rune(s)
	return string(r[:n]) + "…"
}

type parsedPiece struct {
	text    string
	page    int
	locator map[string]any
}

// parsedPieceGroup is one knowledge item's worth of Docling pieces: either all
// pieces of a single-page/embedded document (multi=false, legacy behavior) or
// all pieces belonging to one page of a multi-page document (multi=true).
type parsedPieceGroup struct {
	page   int
	pieces []parsedPiece
	multi  bool
}

// groupPiecesByPage splits parsed pieces into one import group per positive
// Docling page number when a document spans multiple pages. Single-page
// documents, and documents from the embedded parser whose pieces carry page 0,
// keep the legacy single-knowledge grouping.
func groupPiecesByPage(pieces []parsedPiece) []parsedPieceGroup {
	positivePages := make(map[int]struct{})
	for _, p := range pieces {
		if p.page > 0 {
			positivePages[p.page] = struct{}{}
		}
	}
	if len(positivePages) < 2 {
		return []parsedPieceGroup{{pieces: pieces}}
	}
	byPage := make(map[int][]parsedPiece, len(positivePages))
	for _, p := range pieces {
		byPage[p.page] = append(byPage[p.page], p)
	}
	pages := make([]int, 0, len(byPage))
	for page := range byPage {
		pages = append(pages, page)
	}
	sort.Ints(pages)
	groups := make([]parsedPieceGroup, 0, len(pages))
	for _, page := range pages {
		groups = append(groups, parsedPieceGroup{page: page, pieces: byPage[page], multi: true})
	}
	return groups
}

// parseWithDocling runs the document through the Docling worker and splits its
// page/segment output into chunkable pieces. It keeps page and locator
// coordinates so evidence can point back to the source position.
func (s *Service) parseWithDocling(ctx context.Context, rawPath string) ([]parsedPiece, error) {
	res, err := s.Parse.Parse(ctx, rawPath)
	if err != nil {
		return nil, err
	}
	pieces := make([]parsedPiece, 0)
	for _, it := range res.Items {
		t := strings.TrimSpace(it.Text)
		if t == "" {
			continue
		}
		for _, p := range ingest.Chunk(t, 1000, 150) {
			pieces = append(pieces, parsedPiece{text: p, page: it.Page, locator: it.Locator})
		}
	}
	if len(pieces) == 0 {
		t := strings.TrimSpace(res.Text)
		if t == "" {
			return nil, errors.New("parsed document has no extractable text")
		}
		for _, p := range ingest.Chunk(t, 1000, 150) {
			pieces = append(pieces, parsedPiece{text: p, page: 0, locator: nil})
		}
	}
	return pieces, nil
}

func (s *Service) StartSourceImport(ctx context.Context, in SourceImportInput) (domain.SourceDocument, domain.SourceImportJob, error) {
	filename := filepath.Base(strings.TrimSpace(in.Filename))
	data := in.Data
	var mime, sourceType string
	if strings.TrimSpace(in.SourceURL) != "" && len(data) == 0 {
		b, ct, fn, err := downloadSource(ctx, in.SourceURL)
		if err != nil {
			return domain.SourceDocument{}, domain.SourceImportJob{}, err
		}
		data, mime = b, ct
		if filename == "" || filename == "." {
			filename = fn
		}
		sourceType = "url"
	} else {
		sourceType = "upload"
	}
	if filename == "" || filename == "." {
		filename = "untitled.txt"
	}
	if len(data) == 0 {
		return domain.SourceDocument{}, domain.SourceImportJob{}, errors.New("empty source content")
	}
	if in.ProjectID == "" {
		return domain.SourceDocument{}, domain.SourceImportJob{}, errors.New("project_id is required")
	}
	if in.KnowledgeDomain == "" {
		return domain.SourceDocument{}, domain.SourceImportJob{}, errors.New("knowledge_domain is required")
	}
	if in.ACLPolicyID == "" {
		return domain.SourceDocument{}, domain.SourceImportJob{}, errors.New("acl policy is required")
	}
	now := domain.Now()
	doc := domain.SourceDocument{ID: domain.NewID("src"), OriginalFilename: filename, SourceURL: in.SourceURL, SourceType: sourceType, ContentHash: sha256Hex(data), MimeType: mime, SizeBytes: int64(len(data)), ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, ACLPolicyID: in.ACLPolicyID, Status: "active", CreatedBy: in.Actor, CreatedAt: now, UpdatedAt: now}
	rawDir := filepath.Join(s.Cfg.DataDir, "sources")
	if err := os.MkdirAll(rawDir, 0o755); err != nil {
		return doc, domain.SourceImportJob{}, err
	}
	doc.RawFileRef = filepath.Join(rawDir, doc.ID+".blob")
	if err := os.WriteFile(doc.RawFileRef, data, 0o600); err != nil {
		return doc, domain.SourceImportJob{}, err
	}
	if err := s.St.InsertSourceDocument(ctx, doc); err != nil {
		_ = os.Remove(doc.RawFileRef)
		return doc, domain.SourceImportJob{}, err
	}
	job := domain.SourceImportJob{ID: domain.NewID("job"), SourceDocumentID: doc.ID, Status: "queued", TriggeredBy: in.Actor, CreatedAt: now}
	if err := s.St.InsertImportJob(ctx, job); err != nil {
		return doc, job, err
	}
	if err := s.enqueue(ctx, "source_import", "sched", ImportJobPayload{JobID: job.ID}); err != nil {
		return doc, job, err
	}
	if s.Sched == nil {
		go func(id string) { _ = s.ProcessImportJob(context.Background(), id) }(job.ID)
	}
	return doc, job, nil
}

func downloadSource(ctx context.Context, rawURL string) ([]byte, string, string, error) {
	return downloadSourceWith(ctx, rawURL, net.DefaultResolver.LookupIPAddr, defaultSourceDialContext)
}

// downloadSourceWith is downloadSource with injectable name resolution and
// dialing for tests. Production passes the system resolver and net.Dialer.
func downloadSourceWith(ctx context.Context, rawURL string, lookup lookupIPFunc, dial dialContextFunc) ([]byte, string, string, error) {
	u, err := url.Parse(rawURL)
	if err != nil {
		return nil, "", "", fmt.Errorf("invalid source_url: %w", err)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return nil, "", "", errors.New("source_url must use http or https")
	}
	if err := validatePublicSourceURLWith(ctx, u, lookup); err != nil {
		return nil, "", "", err
	}
	client := &http.Client{
		Timeout:       30 * time.Second,
		Transport:     newPublicSourceTransport(lookup, dial),
		CheckRedirect: sourceCheckRedirect(lookup),
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, rawURL, nil)
	if err != nil {
		return nil, "", "", err
	}
	resp, err := client.Do(req)
	if err != nil {
		return nil, "", "", fmt.Errorf("download source: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", "", fmt.Errorf("download source: HTTP %d", resp.StatusCode)
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, 100<<20+1))
	if err != nil {
		return nil, "", "", err
	}
	if len(data) > 100<<20 {
		return nil, "", "", errors.New("source exceeds 100 MiB")
	}
	filename := path.Base(u.Path)
	if filename == "/" || filename == "." {
		filename = "remote-source"
	}
	return data, resp.Header.Get("Content-Type"), filename, nil
}

func (s *Service) ProcessImportJob(ctx context.Context, jobID string) error {
	job, err := s.St.GetImportJob(ctx, jobID)
	if err != nil {
		return err
	}
	if job.Status == "ready" {
		return nil
	}
	doc, err := s.St.GetSourceDocument(ctx, job.SourceDocumentID)
	if err != nil {
		return s.failJob(ctx, job, err)
	}
	now := domain.Now()
	job.Attempt++
	job.StartedAt = &now
	job.Status = "parsing"
	job.ErrorMessage = ""
	if err := s.St.UpdateImportJob(ctx, job); err != nil {
		return err
	}
	var pieces []parsedPiece
	if s.Parse != nil {
		pieces, err = s.parseWithDocling(ctx, doc.RawFileRef)
		if err != nil {
			return s.failJob(ctx, job, err)
		}
	} else {
		data, err := os.ReadFile(doc.RawFileRef)
		if err != nil {
			return s.failJob(ctx, job, err)
		}
		parsed, err := ingest.Parse(doc.OriginalFilename, data)
		if err != nil {
			return s.failJob(ctx, job, err)
		}
		text := strings.TrimSpace(parsed.Text)
		if text == "" {
			return s.failJob(ctx, job, errors.New("parsed document has no extractable text"))
		}
		for _, p := range ingest.Chunk(text, 1000, 150) {
			pieces = append(pieces, parsedPiece{text: p})
		}
	}
	job.Status = "chunking"
	_ = s.St.UpdateImportJob(ctx, job)
	if len(pieces) == 0 {
		return s.failJob(ctx, job, errors.New("no chunks produced"))
	}
	now = domain.Now()
	baseTitle := strings.TrimSuffix(doc.OriginalFilename, filepath.Ext(doc.OriginalFilename))
	if strings.TrimSpace(baseTitle) == "" {
		baseTitle = doc.OriginalFilename
	}
	// SNN-V2 multi-knowledge importer: a multi-page Docling document becomes
	// one knowledge item per page group, while single-page/embedded documents
	// keep the legacy one-knowledge-per-document shape.
	type importBundle struct {
		knowledge domain.Knowledge
		chunks    []domain.KnowledgeChunk
		evidence  []domain.Evidence
	}
	groups := groupPiecesByPage(pieces)
	bundles := make([]importBundle, 0, len(groups))
	indexChunks := make([]backend.IndexChunk, 0, len(pieces))
	knowledgeIDs := make([]string, 0, len(groups))
	for _, group := range groups {
		kID := domain.NewID("k")
		title := baseTitle
		if group.multi {
			title = fmt.Sprintf("%s · P%d", doc.OriginalFilename, group.page)
		}
		summary := strings.TrimSpace(doc.OriginalFilename)
		if len(group.pieces) > 0 {
			summary = group.pieces[0].text
		}
		k := domain.Knowledge{ID: kID, NodeID: kID, Title: truncateRunes(title, 200), Summary: truncateRunes(summary, 1200), ProjectID: doc.ProjectID, KnowledgeDomain: doc.KnowledgeDomain, ACLPolicyID: doc.ACLPolicyID, Status: "active", Confidence: 0.8, SourceType: "rag", SourceDocumentID: doc.ID, Version: 1, CreatedAt: now, UpdatedAt: now}
		// Import stays a trusted direct path (no conflict/dedupe gate), but the
		// evaluated R-03 authority level/reason is persisted for later review.
		k.AuthorityLevel, k.AuthorityReason = s.evaluateAuthority(ctx, k)
		if k.Confidence < s.MVP.ConfidencePublish {
			k.Confidence = s.MVP.ConfidencePublish
		}
		chunks := make([]domain.KnowledgeChunk, 0, len(group.pieces))
		evs := make([]domain.Evidence, 0, len(group.pieces))
		for i, p := range group.pieces {
			vec64 := s.Embedder.Embed(p.text)
			vec := make([]float32, len(vec64))
			for j := range vec64 {
				vec[j] = float32(vec64[j])
			}
			ch := domain.KnowledgeChunk{ID: domain.NewID("chunk"), KnowledgeID: kID, ChunkIndex: i, Content: p.text, ContentHash: sha256Hex([]byte(p.text)), Embedding: vec, ACLPolicyID: doc.ACLPolicyID, PageNo: p.page, SourceDocID: doc.ID}
			chunks = append(chunks, ch)
			// Docling import evidence is server-verified against the chunk text
			// it was created from; the full chunk quote keeps the chain
			// re-verifiable after the raw source blob is removed.
			evs = append(evs, domain.Evidence{
				ID:               domain.NewID("ev"),
				KnowledgeID:      kID,
				ChunkID:          ch.ID,
				EvidenceType:     "doc",
				RefPath:          doc.OriginalFilename,
				PageNo:           p.page,
				Quote:            p.text,
				SourceDocumentID: doc.ID,
				ContentHash:      evidenceHashForQuote(p.text),
				Verification:     VerificationVerifiedChunk,
				VerifiedAt:       now,
			})
			indexChunks = append(indexChunks, backend.IndexChunk{ID: ch.ID, KnowledgeID: kID, Text: ch.Content, Embedding: vec64, ACLPolicyID: doc.ACLPolicyID, Page: p.page, Metadata: p.locator})
		}
		bundles = append(bundles, importBundle{knowledge: k, chunks: chunks, evidence: evs})
		knowledgeIDs = append(knowledgeIDs, kID)
	}
	job.Status = "indexing"
	_ = s.St.UpdateImportJob(ctx, job)
	oldIDs, err := s.St.ListKnowledgeIDsBySource(ctx, doc.ID)
	if err != nil {
		return s.failJob(ctx, job, err)
	}
	if len(oldIDs) > 0 {
		if err := s.deleteIndexedKnowledge(ctx, oldIDs); err != nil {
			return s.failJob(ctx, job, err)
		}
	}
	if err := s.St.DeleteKnowledgeBySource(ctx, doc.ID); err != nil {
		return s.failJob(ctx, job, err)
	}
	for _, b := range bundles {
		if err := s.St.SaveKnowledgeBundle(ctx, b.knowledge, b.chunks, b.evidence, doc.CreatedBy); err != nil {
			return s.failJob(ctx, job, err)
		}
	}
	if s.Search != nil {
		// Import owns the complete chunk set of every new bundle, so the batch
		// may replace stale rows for those knowledge ids in the same commit.
		allowed, aerr := s.embeddingIndexWritesAllowed(ctx)
		if aerr != nil {
			return s.failJob(ctx, job, aerr)
		}
		if allowed {
			if _, ierr := s.indexBatchReplace(ctx, indexChunks, knowledgeIDs); ierr != nil {
				return s.failJob(ctx, job, ierr)
			}
			model, dim := s.indexEmbeddingMeta()
			for _, b := range bundles {
				rev := int64(1)
				if st, gerr := s.St.GetKnowledgeIndexState(ctx, b.knowledge.ID); gerr == nil {
					rev = st.Revision
				}
				fp := indexFingerprintWith(b.knowledge, b.chunks, model, dim)
				if _, merr := s.St.MarkKnowledgeIndexed(ctx, b.knowledge.ID, rev, fp, model, dim); merr != nil {
					return s.failJob(ctx, job, merr)
				}
			}
		}
	}
	// All knowledge rows/chunks are persisted and indexed before any edges are
	// connected, so structure edges see every page member of the document.
	for _, b := range bundles {
		if err := s.connectKnowledge(ctx, b.knowledge, b.chunks); err != nil {
			return s.failJob(ctx, job, err)
		}
	}
	fin := domain.Now()
	job.Status = "ready"
	job.FinishedAt = &fin
	job.ErrorMessage = ""
	if err := s.St.UpdateImportJob(ctx, job); err != nil {
		return err
	}
	_ = s.St.UpdateSourceDocumentStatus(ctx, doc.ID, "active")
	_ = s.audit(ctx, "system", "source_import", "source_document", doc.ID, doc.ACLPolicyID, "allow", fmt.Sprintf("job=%s knowledge=%s", job.ID, strings.Join(knowledgeIDs, ",")))
	return nil
}

func (s *Service) failJob(ctx context.Context, job domain.SourceImportJob, cause error) error {
	fin := domain.Now()
	job.Status = "failed"
	job.FinishedAt = &fin
	job.ErrorMessage = truncateRunes(cause.Error(), 2000)
	_ = s.St.UpdateImportJob(ctx, job)
	_ = s.audit(ctx, "system", "source_import", "source_document", job.SourceDocumentID, "", "deny", cause.Error())
	return cause
}

func (s *Service) ReindexSource(ctx context.Context, id, actor string) (domain.SourceImportJob, error) {
	job, err := s.St.ReindexSource(ctx, id, actor)
	if err != nil {
		return job, err
	}
	if err := s.enqueue(ctx, "source_import", "sched", ImportJobPayload{JobID: job.ID}); err != nil {
		return job, err
	}
	if s.Sched == nil {
		go func(jid string) { _ = s.ProcessImportJob(context.Background(), jid) }(job.ID)
	}
	return job, nil
}

func (s *Service) connectKnowledge(ctx context.Context, k domain.Knowledge, chunks []domain.KnowledgeChunk) error {
	if len(chunks) == 0 {
		return nil
	}
	guard := false
	if acfg, err := s.effectiveActivation(ctx, k.ProjectID, k.KnowledgeDomain); err == nil {
		guard = acfg.SelfReinforcementGuard
	}
	_ = s.St.UpsertActivationNode(ctx, k.ID, "knowledge")
	// Embedding-based explicit links (a conservative bootstrap before Hebbian learning).
	all, err := s.St.ListAllKnowledge(ctx)
	if err != nil {
		return err
	}
	vec := chunks[0].Embedding
	type candidate struct {
		id  string
		sim float64
	}
	var top []candidate
	for _, other := range all {
		if other.ID == k.ID || other.ACLPolicyID != k.ACLPolicyID {
			continue
		}
		// Same-document members are linked by SNN-V2 structure edges; keep
		// embedding similarity for cross-document discovery so a similarity
		// link never masks an adjacent-page structure edge.
		if k.SourceDocumentID != "" && other.SourceDocumentID == k.SourceDocumentID {
			continue
		}
		if guard && k.SourceSessionID != "" && other.SourceSessionID == k.SourceSessionID {
			continue
		}
		oc, err := s.St.GetKnowledgeChunks(ctx, other.ID)
		if err != nil || len(oc) == 0 {
			continue
		}
		ov := oc[0].Embedding
		if len(ov) != len(vec) {
			continue
		}
		a := make([]float64, len(vec))
		b := make([]float64, len(ov))
		for i := range vec {
			a[i] = float64(vec[i])
			b[i] = float64(ov[i])
		}
		sim := search.CosineSimilarity(a, b)
		if sim >= 0.55 {
			top = append(top, candidate{other.ID, sim})
		}
	}
	for i := 0; i < len(top); i++ {
		for j := i + 1; j < len(top); j++ {
			if top[j].sim > top[i].sim {
				top[i], top[j] = top[j], top[i]
			}
		}
	}
	if len(top) > 3 {
		top = top[:3]
	}
	for _, c := range top {
		_ = s.St.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: k.ID, DstID: c.id, EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: domain.Now()})
		_ = s.St.UpsertActivationEdge(ctx, domain.ActivationEdge{SrcID: c.id, DstID: k.ID, EdgeType: "explicit_link", Weight: 0.8, Source: "similarity", UpdatedAt: domain.Now()})
	}
	// SNN-V2: connect knowledge sharing the same non-empty source_document_id
	// within this ACL (explicit_link/source=structure). Multi-page imports emit
	// one knowledge item per page, so adjacent pages materialize 0.6 structure
	// edges here; callers must invoke this after all members are saved.
	scope := map[string]bool{k.ID: true}
	for _, c := range top {
		scope[c.id] = true
	}
	if err := s.connectStructureEdges(ctx, k); err != nil {
		return err
	}
	// Enforce the per-node explicit neighbour cap (20) after adding the new
	// similarity edges and any structure edges.
	if _, err := s.reconcileExplicitNeighborCaps(ctx, scope); err != nil {
		return err
	}
	s.invalidateActivation()
	return nil
}
