package api

import (
	"errors"
	"fmt"
	"io"
	"net/http"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/Jarcem/SEAN/internal/auth"
	"github.com/Jarcem/SEAN/internal/domain"
	"github.com/Jarcem/SEAN/internal/service"
	"github.com/Jarcem/SEAN/internal/store"
)

func (s *Server) handleListSources(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "read", "") {
		writeError(w, forbidden("read permission required"))
		return
	}
	items, err := s.St.ListSourceDocuments(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	allowed := s.allowedACLIDs(p)
	out := make([]domain.SourceDocument, 0, len(items))
	for _, d := range items {
		if containsString(allowed, d.ACLPolicyID) {
			out = append(out, d)
		}
	}
	writeJSON(w, 200, map[string]any{"items": out})
}
func (s *Server) handleGetImportJob(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "read", "") {
		writeError(w, forbidden("read permission required"))
		return
	}
	job, err := s.St.GetImportJob(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, notFound("import job not found"))
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	doc, err := s.St.GetSourceDocument(r.Context(), job.SourceDocumentID)
	if err != nil {
		writeError(w, err)
		return
	}
	if !containsString(s.allowedACLIDs(p), doc.ACLPolicyID) {
		writeError(w, forbidden("no access to this source"))
		return
	}
	writeJSON(w, 200, job)
}
func (s *Server) sourceACLAllowed(p auth.Principal, aclID string) bool {
	if strings.TrimSpace(aclID) == "" {
		return false
	}
	// The base role applies in the key's own ACL; in an explicit binding domain
	// only the binding role applies (auth.Allowed evaluates exactly aclID).
	// Scopes and Casbin are both checked in that domain, so a dynamic binding
	// whose role grants propose can import/reindex in its bound ACL while the
	// key's base role never leaks into another ACL.
	ok, err := s.Auth.Allowed(p, aclID, "knowledge/*", auth.ActionPropose, "")
	return err == nil && ok
}

// allowedUploadExtension restricts uploads to formats the ingest pipeline can
// actually parse; anything else is rejected before it is read into memory.
func allowedUploadExtension(name string) bool {
	switch strings.ToLower(filepath.Ext(name)) {
	case ".txt", ".md", ".markdown", ".csv", ".json", ".html", ".htm", ".docx", ".xlsx", ".pdf":
		return true
	default:
		return false
	}
}
func (s *Server) handleImport(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	// Coarse gate across the key's own ACL and its binding domains; the exact
	// target ACL is checked with sourceACLAllowed once it is known.
	if !s.canAnyDomain(p, "knowledge/*", "propose", "") {
		writeError(w, forbidden("propose permission required"))
		return
	}
	// Total request cap (default 512 MiB, SEAN_MAX_UPLOAD_MB): reject early
	// when Content-Length is already over budget, and wrap the body so chunked
	// or mis-declared requests cannot exceed it either. Per-file (100 MiB),
	// file-count (20) and extension limits below are unchanged.
	maxBytes := s.Cfg.MaxUploadBytes()
	maxMiB := s.Cfg.MaxUploadMB
	if maxMiB <= 0 {
		maxMiB = 512
	}
	if r.ContentLength > maxBytes {
		writeError(w, badRequest(fmt.Sprintf("upload exceeds maximum total size of %d MiB", maxMiB)))
		return
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	ct := strings.ToLower(r.Header.Get("Content-Type"))
	var docs []domain.SourceDocument
	var jobs []domain.SourceImportJob
	projectID, domainName, aclID := "", "", ""
	if strings.HasPrefix(ct, "multipart/form-data") {
		if e := r.ParseMultipartForm(100 << 20); e != nil {
			var maxErr *http.MaxBytesError
			if errors.As(e, &maxErr) || strings.Contains(e.Error(), "request body too large") {
				writeError(w, badRequest(fmt.Sprintf("upload exceeds maximum total size of %d MiB", maxMiB)))
				return
			}
			writeError(w, badRequest("invalid multipart form: "+e.Error()))
			return
		}
		if r.MultipartForm != nil {
			defer r.MultipartForm.RemoveAll()
		}
		projectID = r.FormValue("project_id")
		domainName = r.FormValue("knowledge_domain")
		aclID = r.FormValue("acl_policy_id")
		if aclID == "" {
			aclID = p.ACLPolicyID
		}
		if !s.sourceACLAllowed(p, aclID) {
			writeError(w, forbidden("cannot import into another ACL domain"))
			return
		}
		fs := r.MultipartForm.File["files"]
		if len(fs) == 0 {
			fs = r.MultipartForm.File["files[]"]
		}
		for _, fh := range fs {
			if len(docs) >= 20 {
				writeError(w, badRequest("too many files (max 20)"))
				return
			}
			if !allowedUploadExtension(fh.Filename) {
				writeError(w, badRequest("unsupported file type: "+fh.Filename))
				return
			}
			f, e := fh.Open()
			if e != nil {
				writeError(w, e)
				return
			}
			data, e := io.ReadAll(io.LimitReader(f, 100<<20+1))
			f.Close()
			if e != nil {
				writeError(w, e)
				return
			}
			if len(data) > 100<<20 {
				writeError(w, badRequest("file exceeds 100 MiB"))
				return
			}
			d, j, e := s.Svc.StartSourceImport(r.Context(), service.SourceImportInput{Filename: fh.Filename, Data: data, ProjectID: projectID, KnowledgeDomain: domainName, ACLPolicyID: aclID, Actor: p.Subject()})
			if e != nil {
				writeError(w, e)
				return
			}
			docs = append(docs, d)
			jobs = append(jobs, j)
		}
		if srcURL := strings.TrimSpace(r.FormValue("source_url")); srcURL != "" && len(docs) == 0 {
			d, j, e := s.Svc.StartSourceImport(r.Context(), service.SourceImportInput{SourceURL: srcURL, ProjectID: projectID, KnowledgeDomain: domainName, ACLPolicyID: aclID, Actor: p.Subject()})
			if e != nil {
				writeError(w, e)
				return
			}
			docs = append(docs, d)
			jobs = append(jobs, j)
		}
	} else {
		var in struct {
			SourceURL       string `json:"source_url"`
			ProjectID       string `json:"project_id"`
			KnowledgeDomain string `json:"knowledge_domain"`
			ACLPolicyID     string `json:"acl_policy_id"`
		}
		if e := readJSON(r, &in); e != nil {
			writeError(w, badRequest(e.Error()))
			return
		}
		if in.ACLPolicyID == "" {
			in.ACLPolicyID = p.ACLPolicyID
		}
		if !s.sourceACLAllowed(p, in.ACLPolicyID) {
			writeError(w, forbidden("cannot import into another ACL domain"))
			return
		}
		d, j, e := s.Svc.StartSourceImport(r.Context(), service.SourceImportInput{SourceURL: strings.TrimSpace(in.SourceURL), ProjectID: in.ProjectID, KnowledgeDomain: in.KnowledgeDomain, ACLPolicyID: in.ACLPolicyID, Actor: p.Subject()})
		if e != nil {
			writeError(w, e)
			return
		}
		docs = append(docs, d)
		jobs = append(jobs, j)
	}
	if len(docs) == 0 {
		writeError(w, badRequest("no files or source_url provided"))
		return
	}
	if !s.sourceACLAllowed(p, docs[0].ACLPolicyID) {
		writeError(w, forbidden("cannot import into another ACL domain"))
		return
	}
	items := make([]map[string]any, 0, len(docs))
	for i := range docs {
		items = append(items, map[string]any{"source": docs[i], "job": jobs[i]})
	}
	_ = s.St.InsertAudit(r.Context(), s.actorAuditAtIP(r, p, "source_import_create", "source_document", docs[0].ID, docs[0].ACLPolicyID, "allow", fmt.Sprintf("jobs=%d", len(jobs))))
	writeJSON(w, 202, map[string]any{"job_id": jobs[0].ID, "items": items})
}
func (s *Server) handleReindex(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.canAnyDomain(p, "knowledge/*", "propose", "") {
		writeError(w, forbidden("propose permission required"))
		return
	}
	id := r.PathValue("id")
	doc, err := s.St.GetSourceDocument(r.Context(), id)
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, notFound("source not found"))
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	if !s.sourceACLAllowed(p, doc.ACLPolicyID) {
		writeError(w, forbidden("cannot reindex this source"))
		return
	}
	job, err := s.Svc.ReindexSource(r.Context(), id, p.Subject())
	if err != nil {
		writeError(w, err)
		return
	}
	_ = s.St.InsertAudit(r.Context(), actorAudit(p, "source_reindex", "source_document", id, doc.ACLPolicyID, "allow", "job="+job.ID))
	writeJSON(w, 202, map[string]any{"job_id": job.ID, "job": job})
}
func (s *Server) handleListKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "read", "") {
		writeError(w, forbidden("read permission required"))
		return
	}
	all, err := s.St.ListAllKnowledge(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	allowed := s.allowedACLIDs(p)
	out := make([]domain.Knowledge, 0, len(all))
	// Historical admin view: include_expired=true explicitly includes expired
	// rows (the long-standing default list already includes them, so an absent
	// param keeps existing behavior; include_expired=false filters them out).
	includeExpired := r.URL.Query().Get("include_expired")
	for _, k := range all {
		if !containsString(allowed, k.ACLPolicyID) || k.Status == "deleted" {
			continue
		}
		if includeExpired == "false" && k.Status == "expired" {
			continue
		}
		out = append(out, k)
	}
	limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
	if limit <= 0 || limit > 200 {
		limit = 50
	}
	if len(out) > limit {
		out = out[:limit]
	}
	writeJSON(w, 200, map[string]any{"items": out})
}
func (s *Server) handleGetKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "read", "get_knowledge") {
		writeError(w, forbidden("read permission required"))
		return
	}
	k, err := s.St.GetKnowledge(r.Context(), r.PathValue("id"))
	if errors.Is(err, store.ErrNotFound) {
		writeError(w, notFound("knowledge not found"))
		return
	} else if err != nil {
		writeError(w, err)
		return
	}
	if !containsString(s.allowedACLIDs(p), k.ACLPolicyID) {
		writeError(w, forbidden("no access to this knowledge"))
		return
	}
	chunks, err := s.St.GetKnowledgeChunks(r.Context(), k.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	ev, err := s.St.GetEvidenceForKnowledge(r.Context(), k.ID)
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"knowledge": k, "chunks": chunks, "evidence": ev})
}
func (s *Server) handleCorrectKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	var in map[string]string
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	k, err := s.Svc.CorrectKnowledge(r.Context(), r.PathValue("id"), in["title"], in["summary"], p.Subject())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"knowledge": k})
}

func (s *Server) handlePropose(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "propose", "propose_knowledge") {
		writeError(w, forbidden("propose permission required"))
		return
	}
	var in service.ProposeInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	if in.ProjectID == "" {
		in.ProjectID = "general"
	}
	if in.KnowledgeDomain == "" {
		in.KnowledgeDomain = "general"
	}
	// Optional R-08 breaker attribution: a body session_id wins, otherwise the
	// X-SEAN-Session-Id header is used (same rule as agent search).
	in.SessionID = agentSessionID(in.SessionID, r)
	res, err := s.Svc.ProposeKnowledge(r.Context(), in, p.ID, p.ACLPolicyID)
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 201, res)
}
func (s *Server) handleTurnEvent(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	if !s.can(p, "knowledge/*", "propose", "") {
		writeError(w, forbidden("propose permission required"))
		return
	}
	var in service.TurnEventInput
	if err := readJSON(r, &in); err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	res, err := s.Svc.SubmitTurnConclusion(r.Context(), in, p.ID, p.ACLPolicyID)
	if err != nil {
		if errors.Is(err, store.ErrConflict) {
			writeError(w, conflict(err.Error()))
			return
		}
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 202, res)
}

func (s *Server) handleDeleteKnowledge(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	id := r.PathValue("id")
	if err := s.Svc.DeleteKnowledge(r.Context(), id, p.Subject()); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			writeError(w, notFound("knowledge not found"))
			return
		}
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"deleted": true, "knowledge_id": id})
}
