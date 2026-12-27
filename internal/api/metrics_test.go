package api

import (
	"context"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestHistogramExportsCumulativeBuckets(t *testing.T) {
	m := newMetricSet()
	labels := map[string]string{"route": "/probe"}
	// 3 -> le=5, 50 -> le=50, 200 -> le=250, 15000 -> only +Inf.
	for _, ms := range []float64{3, 50, 200, 15000} {
		m.ObserveHistogram("req_duration_ms", labels, ms)
	}
	rendered := m.render()
	want := []string{
		`sean_req_duration_ms_bucket{route="/probe",le="5"} 1`,
		`sean_req_duration_ms_bucket{route="/probe",le="10"} 1`,
		`sean_req_duration_ms_bucket{route="/probe",le="25"} 1`,
		`sean_req_duration_ms_bucket{route="/probe",le="50"} 2`,
		`sean_req_duration_ms_bucket{route="/probe",le="100"} 2`,
		`sean_req_duration_ms_bucket{route="/probe",le="250"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="500"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="1000"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="2500"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="5000"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="10000"} 3`,
		`sean_req_duration_ms_bucket{route="/probe",le="+Inf"} 4`,
		`sean_req_duration_ms_sum{route="/probe"} 15253.000`,
		`sean_req_duration_ms_count{route="/probe"} 4`,
	}
	for _, line := range want {
		if !strings.Contains(rendered, line+"\n") {
			t.Fatalf("missing %q in rendered metrics:\n%s", line, rendered)
		}
	}
}

func TestHistogramBoundaryValuesLandInMatchingBucket(t *testing.T) {
	m := newMetricSet()
	for _, ms := range []float64{5, 10, 25} {
		m.ObserveHistogram("boundary_ms", map[string]string{}, ms)
	}
	rendered := m.render()
	for _, line := range []string{
		`sean_boundary_ms_bucket{le="5"} 1`,
		`sean_boundary_ms_bucket{le="10"} 2`,
		`sean_boundary_ms_bucket{le="25"} 3`,
		`sean_boundary_ms_bucket{le="+Inf"} 3`,
		`sean_boundary_ms_count{} 3`,
	} {
		if !strings.Contains(rendered, line) {
			t.Fatalf("missing %q in rendered metrics:\n%s", line, rendered)
		}
	}
}

func TestMetricsSchemaVersionGaugeMatchesStore(t *testing.T) {
	srv, st, _, _ := testAPIServer(t)
	ctx := context.Background()
	want, err := st.SchemaVersion(ctx)
	if err != nil {
		t.Fatal(err)
	}
	srv.collectGauges(ctx)
	rendered := srv.Metrics.render()
	needle := "sean_schema_version " + want
	if !strings.Contains(rendered, needle) {
		t.Fatalf("schema_version gauge = want %q in rendered metrics:\n%s", needle, rendered)
	}
}

func TestHTTPRouteLabelsUseMatchedPattern(t *testing.T) {
	srv, _, _, adminKey := testAPIServer(t)
	ts := httptest.NewServer(srv.Handler())
	defer ts.Close()

	secret := "untrusted_segment_9f3c1"
	// A normal parameterized API route: the raw path segment must not leak
	// into labels; the matched pattern must be used instead.
	req, err := http.NewRequest("GET", ts.URL+"/api/knowledge/"+secret, nil)
	if err != nil {
		t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+adminKey)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()

	// A normal static route remains labeled with its pattern.
	resp, err = http.Get(ts.URL + "/health")
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("health = %d", resp.StatusCode)
	}

	// An unknown path must not create an arbitrary route label.
	resp, err = http.Get(ts.URL + "/no-such-route-" + secret)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = io.Copy(io.Discard, resp.Body)
	resp.Body.Close()
	if resp.StatusCode != http.StatusNotFound {
		t.Fatalf("unknown path = %d, want 404", resp.StatusCode)
	}

	resp, err = http.Get(ts.URL + "/metrics")
	if err != nil {
		t.Fatal(err)
	}
	body, err := io.ReadAll(resp.Body)
	resp.Body.Close()
	if err != nil {
		t.Fatal(err)
	}
	if resp.StatusCode != http.StatusOK {
		t.Fatalf("metrics = %d %s", resp.StatusCode, body)
	}
	rendered := string(body)
	if strings.Contains(rendered, secret) {
		t.Fatalf("raw path segment leaked into metrics:\n%s", rendered)
	}
	for _, want := range []string{
		`route="/api/knowledge/{id}"`,
		`route="/health"`,
		`route="unmatched"`,
	} {
		if !strings.Contains(rendered, want) {
			t.Fatalf("missing %q in metrics:\n%s", want, rendered)
		}
	}
}
