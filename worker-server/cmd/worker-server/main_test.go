package main

import "testing"

func TestParseCloudFrontBindings(t *testing.T) {
	bindings, err := parseCloudFrontBindings(`{"proj-abc":{"distribution_id":"ABC123","hostname":"proj-abc.example.com","origin_domain":"bucket.s3.amazonaws.com","origin_path":"/sites/proj-abc"}}`)
	if err != nil {
		t.Fatal(err)
	}
	binding := bindings["proj-abc"]
	if binding.DistributionID != "ABC123" || binding.OriginPath != "/sites/proj-abc" {
		t.Fatalf("parsed binding = %+v", binding)
	}
	for _, invalid := range []string{"", `{"proj":{"distribution_id":"x","unknown":true}}`, `{} {}`} {
		if _, err := parseCloudFrontBindings(invalid); err == nil {
			t.Fatalf("parseCloudFrontBindings accepted %q", invalid)
		}
	}
}
