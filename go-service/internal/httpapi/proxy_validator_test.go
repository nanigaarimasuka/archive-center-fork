package httpapi

import (
	"strings"
	"testing"
)

// ---------------------------------------------------------------------------
// Endpoint validation
// ---------------------------------------------------------------------------

func TestValidateProxyEndpointEmpty(t *testing.T) {
	if err := ValidateProxyEndpoint(""); err == nil {
		t.Error("expected error for empty endpoint")
	}
}

func TestValidateProxyEndpointInvalidURL(t *testing.T) {
	if err := ValidateProxyEndpoint("://not-a-url"); err == nil {
		t.Error("expected error for invalid URL")
	}
}

func TestValidateProxyEndpointUnsupportedScheme(t *testing.T) {
	for _, scheme := range []string{"ftp", "file", "gopher", "data", "javascript"} {
		if err := ValidateProxyEndpoint(scheme + "://example.com"); err == nil {
			t.Errorf("expected error for scheme %s", scheme)
		}
	}
}

func TestValidateProxyEndpointBlockedLocalHosts(t *testing.T) {
	blocked := []string{
		"https://localhost/v1",
		"https://localhost.localdomain/v1",
		"https://ip6-localhost/v1",
		"https://ip6-loopback/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		} else if !strings.Contains(err.Error(), "not allowed") {
			t.Errorf("expected 'not allowed' error for %s, got %v", url, err)
		}
	}
}

func TestValidateProxyEndpointLocalhostPrefix(t *testing.T) {
	blocked := []string{
		"https://localhost.foo.com/v1",
		"https://localhost.internal/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointBlockedMetadata(t *testing.T) {
	blocked := []string{
		"https://metadata/v1",
		"https://metadata.google.internal/v1",
		"https://metadata.aws/v1",
		"https://metadata.azure/v1",
		"https://instance-data/v1",
		"https://instance-data.ec2.internal/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointLoopbackIP(t *testing.T) {
	blocked := []string{
		"https://127.0.0.1/v1",
		"https://[::1]/v1",
		"https://127.255.255.255/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointForOllamaAllowsExplicitLoopback(t *testing.T) {
	allowed := []string{
		"http://localhost:11434",
		"http://127.0.0.1:11434/v1",
		"http://[::1]:11434",
	}
	for _, endpoint := range allowed {
		if err := ValidateProxyEndpointForProvider(endpoint, "ollama"); err != nil {
			t.Errorf("Ollama loopback endpoint %s was rejected: %v", endpoint, err)
		}
	}
}

func TestValidateProxyEndpointForOllamaStillBlocksOtherLocalNetworks(t *testing.T) {
	blocked := []string{
		"http://192.168.1.20:11434",
		"http://169.254.169.254/latest/meta-data",
		"http://0.0.0.0:11434",
		"http://localhost.internal:11434",
	}
	for _, endpoint := range blocked {
		if err := ValidateProxyEndpointForProvider(endpoint, "ollama"); err == nil {
			t.Errorf("Ollama endpoint %s should remain blocked", endpoint)
		}
	}
}

func TestValidateProxyEndpointPrivateIP(t *testing.T) {
	blocked := []string{
		"https://10.0.0.1/v1",
		"https://192.168.1.1/v1",
		"https://172.16.0.1/v1",
		"https://[fc00::1]/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointLinkLocalIP(t *testing.T) {
	blocked := []string{
		"https://169.254.1.1/v1",
		"https://[fe80::1]/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointMulticastIP(t *testing.T) {
	blocked := []string{
		"https://224.0.0.1/v1",
		"https://[ff02::1]/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointUnspecifiedIP(t *testing.T) {
	blocked := []string{
		"https://0.0.0.0/v1",
		"https://[::]/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointReservedIPv4(t *testing.T) {
	// Class E (240.0.0.0/4 excluding 255.255.255.255)
	blocked := []string{
		"https://240.0.0.1/v1",
		"https://250.0.0.1/v1",
	}
	for _, url := range blocked {
		if err := ValidateProxyEndpoint(url); err == nil {
			t.Errorf("expected error for %s", url)
		}
	}
}

func TestValidateProxyEndpointValid(t *testing.T) {
	valid := []string{
		"https://api.openai.com/v1",
		"https://generativelanguage.googleapis.com/v1beta",
		"https://api.githubcopilot.com",
		"https://openrouter.ai/api",
		"https://bigmodel.cn/v1",
		"https://example.com:8080/v1",
	}
	for _, url := range valid {
		if err := ValidateProxyEndpoint(url); err != nil {
			t.Errorf("unexpected error for %s: %v", url, err)
		}
	}
}

// ---------------------------------------------------------------------------
// Secret redaction
// ---------------------------------------------------------------------------
