package config

import (
	"errors"
	"net"
	"net/url"
	"strings"
)

// ValidateEmulatorEndpoint permits only loopback origins
// as an AWS endpoint override, preventing signed requests from reaching
// arbitrary hosts and bypassing the deployment-role assumption.
func ValidateEmulatorEndpoint(raw string) error {
	if raw == "" {
		return nil
	}
	parsed, err := url.Parse(raw)
	if err != nil || (parsed.Scheme != "http" && parsed.Scheme != "https") || parsed.Host == "" || parsed.User != nil || (parsed.Path != "" &&
		parsed.Path != "/") || parsed.RawQuery != "" || parsed.Fragment != "" {
		return errors.New("AWS_ENDPOINT_URL must be a loopback HTTP(S) origin")
	}
	host := strings.TrimSuffix(strings.ToLower(parsed.Hostname()), ".")
	ip := net.ParseIP(host)
	if host != "localhost" && (ip == nil || !ip.IsLoopback()) {
		return errors.New("AWS_ENDPOINT_URL host must be localhost or a loopback IP")
	}
	return nil
}
