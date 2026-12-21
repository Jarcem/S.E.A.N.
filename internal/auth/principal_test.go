package auth

import (
	"reflect"
	"testing"
	"time"

	"github.com/Jarcem/S.E.A.N/internal/domain"
)

func TestSubjectHelpers(t *testing.T) {
	apiKeyCases := []struct {
		in   string
		want string
	}{
		{"key_abc", "key:key_abc"},
		{"key:key_abc", "key:key_abc"},
		{"  key_abc  ", "key:key_abc"},
		{"", ""},
		{"key:", ""},
	}
	for _, tc := range apiKeyCases {
		if got := APIKeySubject(tc.in); got != tc.want {
			t.Errorf("APIKeySubject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	userCases := []struct {
		in   string
		want string
	}{
		{"u1", "user:u1"},
		{"user:u1", "user:u1"},
		{"", ""},
	}
	for _, tc := range userCases {
		if got := UserSubject(tc.in); got != tc.want {
			t.Errorf("UserSubject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}
	roleCases := []struct {
		in   string
		want string
	}{
		{"rd-agent", "role:rd-agent"},
		{"role:admin", "role:admin"},
		{"  reviewer ", "role:reviewer"},
		{"", ""},
	}
	for _, tc := range roleCases {
		if got := RoleSubject(tc.in); got != tc.want {
			t.Errorf("RoleSubject(%q) = %q, want %q", tc.in, got, tc.want)
		}
	}

	subjectCases := []struct {
		name string
		p    Principal
		want string
	}{
		{"api key", Principal{Kind: ActorTypeAPIKey, ID: "key_abc"}, "key:key_abc"},
		{"user", Principal{Kind: ActorTypeUser, ID: "u1"}, "user:u1"},
		{"system", Principal{Kind: ActorTypeSystem, ID: "whatever"}, "system"},
		{"zero", Principal{}, ""},
		{"unset kind defaults to api key", Principal{ID: "key_x"}, "key:key_x"},
	}
	for _, tc := range subjectCases {
		if got := tc.p.Subject(); got != tc.want {
			t.Errorf("%s: Subject() = %q, want %q", tc.name, got, tc.want)
		}
	}
	roleSubjectCases := []struct {
		p    Principal
		want string
	}{
		{Principal{Role: "rd-agent"}, "role:rd-agent"},
		{Principal{Role: "role:admin"}, "role:admin"},
		{Principal{}, ""},
		{Principal{Role: "  "}, ""},
	}
	for _, tc := range roleSubjectCases {
		if got := tc.p.RoleSubject(); got != tc.want {
			t.Errorf("RoleSubject() = %q, want %q", got, tc.want)
		}
	}
}

func TestPrincipalFromAPIKey(t *testing.T) {
	exp := "2027-01-02T03:04:05.123456789Z"
	k := domain.APIKey{
		ID:          "key_abc",
		KeyHash:     "ignored",
		Name:        "agent-1",
		Owner:       "team-x",
		Role:        RoleRDAgent,
		ACLPolicyID: "acl_5",
		Status:      "active",
		Scopes:      []string{" search_knowledge ", "get_knowledge", ""},
		CreatedAt:   "2026-12-21T00:00:00Z",
		ExpiresAt:   &exp,
	}
	p := PrincipalFromAPIKey(k)
	if p.Kind != ActorTypeAPIKey || p.ID != "key_abc" || p.Name != "agent-1" || p.Owner != "team-x" {
		t.Fatalf("identity fields = %+v", p)
	}
	if p.Role != RoleRDAgent || p.ACLPolicyID != "acl_5" || p.Status != KeyStatusActive {
		t.Fatalf("role/acl/status fields = %+v", p)
	}
	if want := (ScopeSet{"search_knowledge", "get_knowledge"}); !reflect.DeepEqual(p.Scopes, want) {
		t.Fatalf("scopes = %v, want %v", p.Scopes, want)
	}
	if p.ExpiresAt == nil {
		t.Fatal("ExpiresAt must be parsed from the stored timestamp")
	}
	wantExp, _ := time.Parse(time.RFC3339Nano, exp)
	if !p.ExpiresAt.Equal(wantExp) {
		t.Fatalf("ExpiresAt = %v, want %v", *p.ExpiresAt, wantExp)
	}
	if !p.IsActive(wantExp.Add(-time.Second)) {
		t.Error("key must be active before expires_at")
	}
	if p.IsActive(wantExp) {
		t.Error("key must be inactive at expires_at")
	}
	if got := p.EffectiveStatus(wantExp); got != KeyStatusExpired {
		t.Errorf("EffectiveStatus(at expiry) = %q, want expired", got)
	}

	// No expiry -> nil pointer, key active.
	noExp := k
	noExp.ExpiresAt = nil
	pNoExp := PrincipalFromAPIKey(noExp)
	if pNoExp.ExpiresAt != nil {
		t.Fatalf("ExpiresAt = %v, want nil", *pNoExp.ExpiresAt)
	}
	if !pNoExp.IsActive(time.Now()) {
		t.Error("key without expiry must be active")
	}

	// Empty expiry string is treated like no expiry.
	empty := "   "
	withEmpty := k
	withEmpty.ExpiresAt = &empty
	if pEmpty := PrincipalFromAPIKey(withEmpty); pEmpty.ExpiresAt != nil {
		t.Errorf("empty expires_at should yield nil ExpiresAt, got %v", *pEmpty.ExpiresAt)
	}

	// An unparseable expiry fails closed: treated as already expired.
	bad := "not-a-timestamp"
	withBad := k
	withBad.ExpiresAt = &bad
	pBad := PrincipalFromAPIKey(withBad)
	if pBad.ExpiresAt == nil {
		t.Fatal("unparseable expires_at must still set ExpiresAt (fail closed)")
	}
	if pBad.IsActive(time.Now()) {
		t.Error("unparseable expires_at must make the key inactive")
	}
	if got := pBad.EffectiveStatus(time.Now()); got != KeyStatusExpired {
		t.Errorf("EffectiveStatus(unparseable expiry) = %q, want expired", got)
	}

	// Empty role and scopes.
	minimal := PrincipalFromAPIKey(domain.APIKey{ID: "key_x", Status: "active"})
	if minimal.RoleSubject() != "" || len(minimal.Scopes) != 0 || !minimal.Scopes.Unrestricted() {
		t.Fatalf("minimal principal = %+v", minimal)
	}
	if minimal.Subject() != "key:key_x" {
		t.Fatalf("minimal subject = %q", minimal.Subject())
	}
}

func TestPrincipalIsActive(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	atNow := now
	cases := []struct {
		name string
		p    Principal
		want bool
	}{
		{"active without expiry", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusActive}, true},
		{"active with future expiry", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusActive, ExpiresAt: &future}, true},
		{"active with past expiry", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusActive, ExpiresAt: &past}, false},
		{"active expiring exactly now", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusActive, ExpiresAt: &atNow}, false},
		{"revoked with future expiry", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusRevoked, ExpiresAt: &future}, false},
		{"expired without expiry", Principal{Kind: ActorTypeAPIKey, ID: "k", Status: KeyStatusExpired}, false},
		{"empty status", Principal{Kind: ActorTypeAPIKey, ID: "k"}, false},
		{"user always active", Principal{Kind: ActorTypeUser, ID: "u1"}, true},
		{"system always active", Principal{Kind: ActorTypeSystem}, true},
		{"zero principal", Principal{}, false},
	}
	for _, tc := range cases {
		if got := tc.p.IsActive(now); got != tc.want {
			t.Errorf("%s: IsActive = %v, want %v", tc.name, got, tc.want)
		}
	}
}

func TestPrincipalEffectiveStatus(t *testing.T) {
	now := time.Date(2026, 12, 21, 12, 0, 0, 0, time.UTC)
	future := now.Add(time.Hour)
	past := now.Add(-time.Hour)
	cases := []struct {
		name string
		p    Principal
		want KeyStatus
	}{
		{"active before expiry", Principal{Kind: ActorTypeAPIKey, Status: KeyStatusActive, ExpiresAt: &future}, KeyStatusActive},
		{"active past expiry becomes expired", Principal{Kind: ActorTypeAPIKey, Status: KeyStatusActive, ExpiresAt: &past}, KeyStatusExpired},
		{"revoked stays revoked", Principal{Kind: ActorTypeAPIKey, Status: KeyStatusRevoked, ExpiresAt: &past}, KeyStatusRevoked},
		{"expired stays expired", Principal{Kind: ActorTypeAPIKey, Status: KeyStatusExpired, ExpiresAt: &future}, KeyStatusExpired},
		{"empty status past expiry", Principal{Kind: ActorTypeAPIKey, ExpiresAt: &past}, KeyStatusExpired},
		{"user is active", Principal{Kind: ActorTypeUser, ID: "u1", Status: KeyStatusRevoked}, KeyStatusActive},
		{"system is active", Principal{Kind: ActorTypeSystem}, KeyStatusActive},
	}
	for _, tc := range cases {
		if got := tc.p.EffectiveStatus(now); got != tc.want {
			t.Errorf("%s: EffectiveStatus = %q, want %q", tc.name, got, tc.want)
		}
	}
}

func TestPrincipalActor(t *testing.T) {
	p := Principal{Kind: ActorTypeAPIKey, ID: "key_abc", Name: "agent-1", Owner: "team-x", Role: RoleRDAgent}
	a := p.Actor()
	want := Actor{Type: ActorTypeAPIKey, Name: "agent-1", Subject: "key:key_abc", ID: "key_abc", Owner: "team-x"}
	if a != want {
		t.Fatalf("Actor() = %+v, want %+v", a, want)
	}

	if got := (Principal{Kind: ActorTypeAPIKey, ID: "key_noid"}).Actor(); got.Name != "key_noid" || got.Subject != "key:key_noid" {
		t.Errorf("unnamed api key actor = %+v", got)
	}
	if got := (Principal{Kind: ActorTypeUser, ID: "u1"}).Actor(); got.Name != "u1" || got.Type != ActorTypeUser || got.Subject != "user:u1" {
		t.Errorf("unnamed user actor = %+v", got)
	}
	if got := (Principal{Kind: ActorTypeSystem}).Actor(); got.Name != "system" || got.Subject != "system" {
		t.Errorf("system principal actor = %+v", got)
	}
	if got := SystemActor(); got != (Actor{Type: ActorTypeSystem, Name: "system", Subject: "system"}) {
		t.Errorf("SystemActor() = %+v", got)
	}
}

func TestParseTimestamp(t *testing.T) {
	good := []struct {
		in   string
		want time.Time
	}{
		{"2026-12-21T13:00:00Z", time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)},
		{"2026-12-21T13:00:00.123456789Z", time.Date(2026, 12, 21, 13, 0, 0, 123456789, time.UTC)},
		{"2026-12-21T21:00:00+08:00", time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)},
		{"2026-12-21 13:00:00", time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)},
		{" 2026-12-21T13:00:00Z ", time.Date(2026, 12, 21, 13, 0, 0, 0, time.UTC)},
	}
	for _, tc := range good {
		got, err := ParseTimestamp(tc.in)
		if err != nil {
			t.Errorf("ParseTimestamp(%q): %v", tc.in, err)
			continue
		}
		if !got.Equal(tc.want) {
			t.Errorf("ParseTimestamp(%q) = %v, want %v", tc.in, got, tc.want)
		}
	}
	bad := []string{"", "   ", "2026/12/21", "not a time", "2026-12-21T13:00:00", "2026-13-01T00:00:00Z"}
	for _, in := range bad {
		if got, err := ParseTimestamp(in); err == nil {
			t.Errorf("ParseTimestamp(%q) = %v, want error", in, got)
		}
	}
}

func TestActorTypeAndKeyStatusValid(t *testing.T) {
	for _, at := range []ActorType{ActorTypeAPIKey, ActorTypeUser, ActorTypeSystem} {
		if !at.Valid() {
			t.Errorf("ActorType(%q).Valid() = false", at)
		}
	}
	if ActorType("").Valid() || ActorType("robot").Valid() {
		t.Error("unknown actor types must not be valid")
	}
	for _, st := range []KeyStatus{KeyStatusActive, KeyStatusRevoked, KeyStatusExpired} {
		if !st.Valid() {
			t.Errorf("KeyStatus(%q).Valid() = false", st)
		}
	}
	if KeyStatus("").Valid() || KeyStatus("disabled").Valid() {
		t.Error("unknown key statuses must not be valid")
	}
}
