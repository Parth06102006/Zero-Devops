package main

import (
	"testing"

	"github.com/spf13/viper"
)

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

func TestReadAWSInt32(t *testing.T) {
	const key = "TEST_AWS_INT32"
	if err := viper.BindEnv(key); err != nil {
		t.Fatal(err)
	}
	t.Setenv(key, "8080")
	if got, err := readAWSInt32(key); got != 8080 || err != nil {
		t.Fatalf("readAWSInt32 = %d, %v", got, err)
	}
	t.Setenv(key, "4294975376")
	if _, err := readAWSInt32(key); err == nil {
		t.Fatal("readAWSInt32 accepted an overflowing port")
	}
}
