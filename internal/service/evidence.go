package service

import (
	"context"
	"errors"
	"regexp"
	"strconv"
	"strings"

	"github.com/Jarcem/S.E.A.N/internal/domain"
	"github.com/Jarcem/S.E.A.N/internal/store"
)

// Evidence verification statuses persisted on evidence.verification.
//
// The chain is intentionally independent of the raw source blob: Docling
// associates evidence with a persisted chunk (and the source document id),
// so deleting the raw file after import must not invalidate the evidence.
// External/manual references are never upgraded to a verified status.
const (
	VerificationVerifiedChunk  = "verified_chunk"
	VerificationVerifiedSource = "verified_source"
	VerificationVerifiedDigest = "verified_digest"
	VerificationMismatch       = "mismatch"
	VerificationSelfAttested   = "self_attested"
)

// IsVerifiedEvidence reports whether a verification status proves the
// evidence against server-side stored content (chunk/source/digest).
func IsVerifiedEvidence(verification string) bool {
	return strings.HasPrefix(strings.TrimSpace(verification), "verified_")
}

// normalizeEvidenceText collapses whitespace and case so quotes match the
// stored chunk/digest regardless of line wrapping or capitalization.
func normalizeEvidenceText(s string) string {
	return strings.Join(strings.Fields(strings.ToLower(s)), " ")
}

// evidenceHashForQuote returns the canonical content hash for a verified
// evidence chain: sha256 of the normalized quote. An empty normalized quote
// has no quote hash; callers fall back to the chunk hash.
func evidenceHashForQuote(quote string) string {
	normalized := normalizeEvidenceText(quote)
	if normalized == "" {
		return ""
	}
	return sha256Hex([]byte(normalized))
}

// evidenceHashMatchesClaim validates an optional caller-supplied content_hash.
// Callers may hash the raw quote, the normalized quote, or (for chunk/source
// evidence) the stored chunk content hash; anything else is a tampered chain.
func evidenceHashMatchesClaim(claimed, computed, rawQuote, chunkHash string) bool {
	claimed = strings.TrimSpace(claimed)
	if claimed == "" {
		return true
	}
	candidates := []string{computed, strings.TrimSpace(chunkHash)}
	if raw := strings.TrimSpace(rawQuote); raw != "" {
		candidates = append(candidates, sha256Hex([]byte(raw)))
	}
	for _, c := range candidates {
		if c != "" && strings.EqualFold(claimed, c) {
			return true
		}
	}
	return false
}

var chatEvidenceRefPattern = regexp.MustCompile(`^session:(.+)#turn-(\d+)(?:\.\.(\d+))?$`)

// parseChatEvidenceRef parses `session:<sid>#turn-N` and
// `session:<sid>#turn-N..M` distillation evidence references.
func parseChatEvidenceRef(ref string) (sessionID string, fromSeq, toSeq int, ok bool) {
	ref = strings.TrimSpace(ref)
	m := chatEvidenceRefPattern.FindStringSubmatch(ref)
	if m == nil {
		return "", 0, 0, false
	}
	sessionID = strings.TrimSpace(m[1])
	if sessionID == "" {
		return "", 0, 0, false
	}
	from, err := strconv.Atoi(m[2])
	if err != nil || from <= 0 {
		return "", 0, 0, false
	}
	to := from
	if m[3] != "" {
		to, err = strconv.Atoi(m[3])
		if err != nil || to <= 0 || to < from {
			return "", 0, 0, false
		}
	}
	return sessionID, from, to, true
}

// VerifyEvidenceChain verifies one evidence item against server-side stored
// content and fills in its verification metadata. It returns an error only for
// storage failures; verification failures are reported as
// Verification == VerificationMismatch so callers can persist the outcome and
// hold the candidate for review.
//
// Rules (in order):
//  1. chunk_id: the chunk exists, belongs to aclID, matches the claimed
//     source_document_id (when given), and the normalized quote is a substring
//     of the chunk content -> verified_chunk.
//  2. no chunk_id, but source_document_id or ref_path resolves a source
//     document in aclID: search that document's chunks for the normalized
//     quote -> verified_source (with the owning chunk/source filled in).
//  3. chat evidence (`evidence_type=chat` or a session:<sid>#turn-N[..M]
//     ref_path): load the turn_conclusion rows and match the normalized quote
//     against the joined conclusion digests (or content when present) ->
//     verified_digest.
//  4. anything else is an external/manual reference -> self_attested. No
//     VerifiedAt is fabricated.
func (s *Service) VerifyEvidenceChain(ctx context.Context, ev domain.Evidence, aclID string) (domain.Evidence, error) {
	aclID = strings.TrimSpace(aclID)
	out := ev
	claimedSource := strings.TrimSpace(ev.SourceDocumentID)
	claimedHash := strings.TrimSpace(ev.ContentHash)
	rawQuote := ev.Quote
	normalizedQuote := normalizeEvidenceText(rawQuote)

	mismatch := func() (domain.Evidence, error) {
		out.Verification = VerificationMismatch
		out.VerifiedAt = ""
		return out, nil
	}

	verifyAgainstChunk := func(chunk domain.KnowledgeChunk, status, resolvedSource string) (domain.Evidence, error) {
		if aclID == "" || chunk.ACLPolicyID != aclID {
			return mismatch()
		}
		actualSource := strings.TrimSpace(resolvedSource)
		if actualSource == "" {
			actualSource = strings.TrimSpace(chunk.SourceDocID)
		}
		if claimedSource != "" && actualSource != claimedSource {
			return mismatch()
		}
		if actualSource != "" {
			if d, derr := s.St.GetSourceDocument(ctx, actualSource); derr == nil {
				if d.ACLPolicyID != aclID {
					return mismatch()
				}
			} else if !errors.Is(derr, store.ErrNotFound) {
				return domain.Evidence{}, derr
			}
		}
		computed := evidenceHashForQuote(rawQuote)
		if computed == "" {
			computed = strings.TrimSpace(chunk.ContentHash)
			if computed == "" {
				computed = sha256Hex([]byte(normalizeEvidenceText(chunk.Content)))
			}
		}
		if !evidenceHashMatchesClaim(claimedHash, computed, rawQuote, chunk.ContentHash) {
			return mismatch()
		}
		if ev.PageNo > 0 && chunk.PageNo > 0 && ev.PageNo != chunk.PageNo {
			return mismatch()
		}
		out.ChunkID = chunk.ID
		switch {
		case claimedSource != "":
			out.SourceDocumentID = claimedSource
		case actualSource != "":
			out.SourceDocumentID = actualSource
		}
		if chunk.PageNo > 0 {
			out.PageNo = chunk.PageNo
		}
		out.ContentHash = computed
		out.Verification = status
		out.VerifiedAt = domain.Now()
		return out, nil
	}

	// (1) Explicit chunk link.
	if chunkID := strings.TrimSpace(ev.ChunkID); chunkID != "" {
		chunk, err := s.St.GetKnowledgeChunk(ctx, chunkID)
		if errors.Is(err, store.ErrNotFound) {
			return mismatch()
		}
		if err != nil {
			return domain.Evidence{}, err
		}
		if aclID == "" || chunk.ACLPolicyID != aclID {
			return mismatch()
		}
		actualSource := strings.TrimSpace(chunk.SourceDocID)
		if actualSource == "" {
			// Legacy chunks may predate source_doc_id; fall back to the owning
			// knowledge row's source_document_id.
			if k, kerr := s.St.GetKnowledge(ctx, chunk.KnowledgeID); kerr == nil {
				if k.ACLPolicyID != aclID {
					return mismatch()
				}
				actualSource = strings.TrimSpace(k.SourceDocumentID)
			} else if !errors.Is(kerr, store.ErrNotFound) {
				return domain.Evidence{}, kerr
			}
		}
		if claimedSource != "" && actualSource != claimedSource {
			return mismatch()
		}
		if normalizedQuote != "" && !strings.Contains(normalizeEvidenceText(chunk.Content), normalizedQuote) {
			return mismatch()
		}
		return verifyAgainstChunk(chunk, VerificationVerifiedChunk, actualSource)
	}

	// (2) Source-document link (no chunk_id): resolve the document in this ACL
	// and search its chunks for the normalized quote.
	ref := strings.TrimSpace(ev.RefPath)
	var doc *domain.SourceDocument
	if claimedSource != "" {
		d, err := s.St.GetSourceDocument(ctx, claimedSource)
		if errors.Is(err, store.ErrNotFound) {
			return mismatch()
		}
		if err != nil {
			return domain.Evidence{}, err
		}
		if aclID == "" || d.ACLPolicyID != aclID {
			return mismatch()
		}
		doc = &d
	} else if ref != "" {
		docs, err := s.St.ListSourceDocumentsByReference(ctx, ref)
		if err != nil {
			return domain.Evidence{}, err
		}
		if len(docs) > 0 {
			var sameACL []domain.SourceDocument
			for _, d := range docs {
				if d.ACLPolicyID == aclID {
					sameACL = append(sameACL, d)
				}
			}
			if len(sameACL) == 0 {
				// The reference names an internal source that belongs to a
				// different ACL; never downgrade it to self-attested.
				return mismatch()
			}
			doc = &sameACL[0]
		}
	}
	if doc != nil {
		if normalizedQuote == "" {
			return mismatch()
		}
		chunks, err := s.St.ListChunksBySourceDocument(ctx, doc.ID, aclID)
		if err != nil {
			return domain.Evidence{}, err
		}
		for _, chunk := range chunks {
			if strings.Contains(normalizeEvidenceText(chunk.Content), normalizedQuote) {
				return verifyAgainstChunk(chunk, VerificationVerifiedSource, doc.ID)
			}
		}
		return mismatch()
	}

	// (3) Chat/distillation evidence: compare with the stored conclusion
	// digest (or content while it is still retained).
	evidenceType := strings.ToLower(strings.TrimSpace(ev.EvidenceType))
	if evidenceType == "chat" || strings.HasPrefix(strings.ToLower(ref), "session:") {
		sessionID, fromSeq, toSeq, ok := parseChatEvidenceRef(ref)
		if !ok || normalizedQuote == "" {
			return mismatch()
		}
		rows, err := s.St.ListTurnConclusionsBySessionRange(ctx, sessionID, fromSeq, toSeq)
		if err != nil {
			return domain.Evidence{}, err
		}
		if len(rows) == 0 || len(rows) != toSeq-fromSeq+1 {
			return mismatch()
		}
		var digests, contents []string
		for _, tc := range rows {
			if aclID == "" || tc.ACLPolicyID != aclID {
				return mismatch()
			}
			if d := strings.TrimSpace(tc.ConclusionDigest); d != "" {
				digests = append(digests, d)
			}
			if c := strings.TrimSpace(tc.Content); c != "" {
				contents = append(contents, c)
			}
		}
		matched := len(digests) > 0 && normalizedQuote == normalizeEvidenceText(strings.Join(digests, " / "))
		if !matched && len(contents) > 0 {
			matched = normalizedQuote == normalizeEvidenceText(strings.Join(contents, "\n\n"))
		}
		if !matched {
			return mismatch()
		}
		if computed := evidenceHashForQuote(rawQuote); computed != "" {
			out.ContentHash = computed
		}
		out.Verification = VerificationVerifiedDigest
		out.VerifiedAt = domain.Now()
		return out, nil
	}

	// (4) External/manual reference: self-attested only.
	out.Verification = VerificationSelfAttested
	out.VerifiedAt = ""
	if computed := evidenceHashForQuote(rawQuote); computed != "" {
		out.ContentHash = computed
	}
	return out, nil
}
