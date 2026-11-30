package main

import (
	"errors"
	"os"
	"testing"
	"time"
)

// TestAzLive talks to the real dev.azure.com and the real az / git tools of the machine (CI sets
// SHIPTOP_LIVE=1). Nobody is signed in there, so every way in must fail cleanly and quickly:
// no hang, no window, and a refused sign-in must be recognised as such.
func TestAzLive(t *testing.T) {
	if os.Getenv("SHIPTOP_LIVE") == "" {
		t.Skip("set SHIPTOP_LIVE=1 to run against dev.azure.com")
	}
	o, _ := parseOrg("microsoft")
	s := &azSession{org: o, auth: azAuth{header: basicAuth("", "not-a-token")}}
	var cd map[string]any
	err := s.get(o.Base+"/_apis/connectionData", &cd)
	t.Logf("dev.azure.com with a bad token: %v", err)
	if !errors.Is(err, errAuth) {
		t.Fatalf("a refused token must be reported as a refused sign-in, got %v", err)
	}
	for _, src := range []azSource{{"Azure CLI", azCLIAuth}, {"Git Credential Manager", gitAuth}} {
		t0 := time.Now()
		a, err := src.get(o, false)
		t.Logf("%s: %v in %s", src.name, err, time.Since(t0).Round(time.Millisecond))
		if err == nil {
			t.Logf("%s returned a credential (%s); this machine is signed in", src.name, a.source)
			continue
		}
		if time.Since(t0) > 60*time.Second {
			t.Fatalf("%s took %s", src.name, time.Since(t0))
		}
	}
}
