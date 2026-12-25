package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// ValidateEmulatorEndpoint permits only loopback or the Compose LocalStack
// service as an AWS endpoint override, preventing signed requests from reaching
// arbitrary hosts and bypassing the deployment-role assumption.
func ValidateEmulatorEndpoint(raw string) error {
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" &&
		parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("AWS_ENDPOINT_URL must be a LocalStack or loopback HTTP(S) origin")
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	ip := net.ParseIP(host)
	if host != "localhost" && host != "localstack" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("AWS_ENDPOINT_URL host must be localhost, loopback, or localstack")
	}
	return nil
}
