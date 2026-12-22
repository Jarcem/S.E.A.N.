package api

import (
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/auth"
	"github.com/Jarcem/S.E.A.N/internal/wiki"
)

// wikiShortHash keeps commit hashes readable in the admin UI.
func wikiShortHash(h string) string {
	if len(h) > 10 {
		return h[:10]
	}
	return h
}

func wikiVersionMeta(v wiki.Version) map[string]string {
	var meta map[string]string
	if err := json.Unmarshal([]byte(v.Message), &meta); err != nil || meta == nil {
		meta = map[string]string{}
	}
	return meta
}

func wikiMetaInt(meta map[string]string, key string) (int, bool) {
	raw := strings.TrimSpace(meta[key])
	if raw == "" {
		return 0, false
	}
	n, err := strconv.Atoi(raw)
	if err != nil {
		return 0, false
	}
	return n, true
}

func wikiMetaFloat(meta map[string]string, key string) (float64, bool) {
	raw := strings.TrimSpace(meta[key])
	if raw == "" {
		return 0, false
	}
	n, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		return 0, false
	}
	return n, true
}

func wikiTitleFromContent(content string) string {
	for _, line := range strings.Split(content, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "# ") {
			if t := strings.TrimSpace(strings.TrimPrefix(line, "# ")); t != "" {
				return t
			}
		}
	}
	return ""
}

func wikiExcerpt(content string, maxRunes int) string {
	s := strings.Join(strings.Fields(content), " ")
	r := []rune(s)
	if len(r) > maxRunes {
		return string(r[:maxRunes]) + "…"
	}
	return s
}

func (s *Server) handleListWiki(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := r.Context()
	now := time.Now().UTC().Format(time.RFC3339)
	if s.Svc.Wiki == nil {
		writeJSON(w, http.StatusOK, map[string]any{"items": []any{}, "total": 0, "generated_at": now})
		return
	}
	nodes, err := s.Svc.Wiki.List()
	if err != nil {
		writeError(w, err)
		return
	}
	items := make([]map[string]any, 0, len(nodes))
	for _, n := range nodes {
		item := map[string]any{
			"node_id":       n.NodeID,
			"commit_hash":   n.CommitHash,
			"commit_short":  wikiShortHash(n.CommitHash),
			"updated_at":    n.Timestamp.UTC().Format(time.RFC3339),
			"excerpt":       "",
			"version_count": 0,
		}
		k, kerr := s.St.GetKnowledgeByNode(ctx, n.NodeID)
		if kerr == nil {
			item["knowledge_id"] = k.ID
			item["title"] = k.Title
			item["project_id"] = k.ProjectID
			item["knowledge_domain"] = k.KnowledgeDomain
			item["status"] = k.Status
			item["version"] = k.Version
			item["confidence"] = k.Confidence
			item["created_at"] = k.CreatedAt
			item["source_type"] = k.SourceType
		} else {
			if v := strings.TrimSpace(n.Meta["knowledge_id"]); v != "" {
				item["knowledge_id"] = v
			}
			if v := strings.TrimSpace(n.Meta["project_id"]); v != "" {
				item["project_id"] = v
			}
			if v := strings.TrimSpace(n.Meta["knowledge_domain"]); v != "" {
				item["knowledge_domain"] = v
			}
			if v := strings.TrimSpace(n.Meta["status"]); v != "" {
				item["status"] = v
			}
			if v, ok := wikiMetaInt(n.Meta, "version"); ok {
				item["version"] = v
			}
			if v, ok := wikiMetaFloat(n.Meta, "confidence"); ok {
				item["confidence"] = v
			}
			if v := strings.TrimSpace(n.Meta["created_at"]); v != "" {
				item["created_at"] = v
			}
		}
		if content, _, rerr := s.Svc.Wiki.Read(n.NodeID); rerr == nil {
			item["excerpt"] = wikiExcerpt(content, 160)
			if _, ok := item["title"]; !ok {
				if t := wikiTitleFromContent(content); t != "" {
					item["title"] = t
				}
			}
		}
		if _, ok := item["title"]; !ok {
			item["title"] = n.NodeID
		}
		if versions, lerr := s.Svc.Wiki.Log(n.NodeID); lerr == nil {
			item["version_count"] = len(versions)
		}
		items = append(items, item)
	}
	writeJSON(w, http.StatusOK, map[string]any{"items": items, "total": len(items), "generated_at": now})
}

func (s *Server) handleGetWiki(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	ctx := r.Context()
	nodeID := r.PathValue("id")
	if s.Svc.Wiki == nil {
		writeError(w, notFound("LLM-Wiki is not available"))
		return
	}
	content, tip, err := s.Svc.Wiki.Read(nodeID)
	if err != nil {
		if errors.Is(err, wiki.ErrNotFound) {
			writeError(w, notFound("wiki node not found"))
			return
		}
		writeError(w, err)
		return
	}
	versions, err := s.Svc.Wiki.Log(nodeID)
	if err != nil {
		if errors.Is(err, wiki.ErrNotFound) {
			writeError(w, notFound("wiki node not found"))
			return
		}
		writeError(w, err)
		return
	}
	viewCommit := tip
	viewContent := content
	isCurrent := true
	if requested := strings.TrimSpace(r.URL.Query().Get("commit")); requested != "" && requested != tip {
		historical, verr := s.Svc.Wiki.ReadVersion(nodeID, requested)
		if verr != nil {
			writeError(w, badRequest("unknown or unrelated wiki version"))
			return
		}
		viewCommit = requested
		viewContent = historical
		isCurrent = false
	}
	versionsOut := make([]map[string]any, 0, len(versions))
	metaByCommit := make(map[string]map[string]string, len(versions))
	var tipTimestamp, viewTimestamp string
	for _, v := range versions {
		meta := wikiVersionMeta(v)
		metaByCommit[v.CommitHash] = meta
		entry := map[string]any{
			"commit_hash":  v.CommitHash,
			"commit_short": wikiShortHash(v.CommitHash),
			"timestamp":    v.Timestamp.UTC().Format(time.RFC3339),
			"meta":         meta,
			"is_current":   v.CommitHash == tip,
			"is_viewed":    v.CommitHash == viewCommit,
		}
		if n, ok := wikiMetaInt(meta, "version"); ok {
			entry["version"] = n
		}
		if st := strings.TrimSpace(meta["status"]); st != "" {
			entry["status"] = st
		}
		if v.CommitHash == tip {
			tipTimestamp = v.Timestamp.UTC().Format(time.RFC3339)
		}
		if v.CommitHash == viewCommit {
			viewTimestamp = v.Timestamp.UTC().Format(time.RFC3339)
		}
		versionsOut = append(versionsOut, entry)
	}
	viewMeta := metaByCommit[viewCommit]
	out := map[string]any{
		"node_id":         nodeID,
		"commit_hash":     tip,
		"view_commit":     viewCommit,
		"is_current":      isCurrent,
		"content":         viewContent,
		"current_content": content,
		"versions":        versionsOut,
		"updated_at":      tipTimestamp,
		"view_timestamp":  viewTimestamp,
		"knowledge":       nil,
		"chunks":          []any{},
		"evidence":        []any{},
	}
	if out["updated_at"] == "" {
		out["updated_at"] = tipTimestamp
	}
	k, kerr := s.St.GetKnowledgeByNode(ctx, nodeID)
	if kerr == nil {
		out["knowledge"] = k
		out["knowledge_id"] = k.ID
		out["title"] = k.Title
		out["project_id"] = k.ProjectID
		out["knowledge_domain"] = k.KnowledgeDomain
		out["confidence"] = k.Confidence
		out["source_type"] = k.SourceType
		out["owner"] = k.Owner
		out["created_at"] = k.CreatedAt
		out["current_version"] = k.Version
		out["current_status"] = k.Status
		if chunks, cerr := s.St.GetKnowledgeChunks(ctx, k.ID); cerr == nil {
			out["chunks"] = chunks
		}
		if ev, everr := s.St.GetEvidenceForKnowledge(ctx, k.ID); everr == nil {
			out["evidence"] = ev
		}
	} else {
		title := ""
		if viewMeta != nil {
			title = strings.TrimSpace(viewMeta["title"])
			for _, key := range []string{"knowledge_id", "project_id", "knowledge_domain", "status", "created_at", "source_type", "owner"} {
				if out[key] == nil {
					if v := strings.TrimSpace(viewMeta[key]); v != "" {
						out[key] = v
					}
				}
			}
			if v, ok := wikiMetaInt(viewMeta, "version"); ok {
				out["current_version"] = v
			}
			if v, ok := wikiMetaFloat(viewMeta, "confidence"); ok {
				out["confidence"] = v
			}
			if v := strings.TrimSpace(viewMeta["status"]); v != "" {
				out["current_status"] = v
			}
		}
		if title == "" {
			title = wikiTitleFromContent(content)
		}
		if title == "" {
			title = nodeID
		}
		out["title"] = title
	}
	if viewMeta != nil {
		if v, ok := wikiMetaInt(viewMeta, "version"); ok {
			out["version"] = v
		} else if cur, ok := out["current_version"].(int); ok {
			out["version"] = cur
		}
		if st := strings.TrimSpace(viewMeta["status"]); st != "" {
			out["status"] = st
		} else if cur, ok := out["current_status"].(string); ok {
			out["status"] = cur
		}
	}
	writeJSON(w, http.StatusOK, out)
}

func (s *Server) handleRollbackWiki(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	nodeID := r.PathValue("id")
	var in struct {
		CommitHash string `json:"commit_hash"`
	}
	if err := readJSON(r, &in); err != nil {
		writeError(w, err)
		return
	}
	knowledgeID, err := s.Svc.RollbackWikiVersion(r.Context(), nodeID, in.CommitHash, p.Subject())
	if err != nil {
		writeError(w, badRequest(err.Error()))
		return
	}
	writeJSON(w, 200, map[string]any{"node_id": nodeID, "commit_hash": in.CommitHash, "knowledge_id": knowledgeID})
}

func (s *Server) handleReconcileWiki(w http.ResponseWriter, r *http.Request, p auth.Principal) {
	n, err := s.Svc.ReconcileWiki(r.Context())
	if err != nil {
		writeError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"published": n})
}
