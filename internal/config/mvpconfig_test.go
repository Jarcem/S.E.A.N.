package config

import "testing"

func TestGenerateMVPConfigDeterministicAndValid(t *testing.T) {
	a := GenerateMVPConfig(20261221)
	b := GenerateMVPConfig(20261221)
	if a != b {
		t.Fatalf("same seed produced different config: %+v vs %+v", a, b)
	}
	if err := a.Validate(); err != nil {
		t.Fatalf("generated config invalid: %v", err)
	}
	sum := a.SearchVector + a.SearchBM25 + a.SearchActivation
	if sum < 0.99 || sum > 1.01 {
		t.Fatalf("weights do not sum to one: %v", sum)
	}
	if a.SearchActivation < 0 {
		t.Fatalf("negative activation weight: %v", a.SearchActivation)
	}
	if c := GenerateMVPConfig(20261222); c == a {
		t.Fatal("different seed unexpectedly produced identical config")
	}
}
