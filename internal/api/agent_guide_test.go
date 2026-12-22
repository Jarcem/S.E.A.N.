package api

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestAgentGuideReturnsContract(t *testing.T) {
	s := &Server{}
	req := httptest.NewRequest(http.MethodGet, "/api/agent/guide", nil)
	rec := httptest.NewRecorder()
	s.handleAgentGuide(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	var out struct {
		ContractVersion      string            `json:"contract_version"`
		InstructionsMarkdown string            `json:"instructions_markdown"`
		MCPInstructions      string            `json:"mcp_instructions"`
		Tools                map[string]string `json:"tools"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode guide: %v", err)
	}
	if out.ContractVersion != agentUsageContractVersion {
		t.Fatalf("contract_version = %q, want %q", out.ContractVersion, agentUsageContractVersion)
	}
	if !strings.Contains(out.InstructionsMarkdown, "search_knowledge") {
		t.Fatal("instructions_markdown missing search_knowledge")
	}
	if !strings.Contains(out.MCPInstructions, "search_knowledge") {
		t.Fatal("mcp_instructions missing search_knowledge")
	}
	if len(out.Tools) < 3 {
		t.Fatalf("tools = %d, want >= 3", len(out.Tools))
	}
}

func TestMCPUsageInstructionsNonEmpty(t *testing.T) {
	if mcpUsageInstructions == "" || !strings.Contains(mcpUsageInstructions, "search_knowledge") {
		t.Fatal("mcpUsageInstructions must reference search_knowledge")
	}
}
