package config

import (
	"strings"
	"testing"
)

func TestValidateRequiresRealPublicOriginOutsideTestMode(t *testing.T) {
	c := Config{
		PublicURL: "http://localhost:8080",
		OIDC:      OIDC{Issuer: "https://sso.example.test", ClientID: "ideas", ClientSecret: "secret"},
	}
	if err := c.Validate(); err == nil || !strings.Contains(err.Error(), "real public origin") {
		t.Fatalf("localhost must be rejected in production, got %v", err)
	}

	c.TestMode = true
	if err := c.Validate(); err != nil {
		t.Fatalf("test mode may use a loopback origin: %v", err)
	}

	c.TestMode = false
	c.PublicURL = "https://ideas.example.test"
	if err := c.Validate(); err != nil {
		t.Fatalf("a real origin with OIDC must validate: %v", err)
	}
}
