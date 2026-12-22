package web

import (
	"crypto/sha256"
	"encoding/base64"
	"strings"
	"testing"
)

func TestCSPHashesInlineScripts(t *testing.T) {
	a, b := "document.documentElement.dataset.theme = 'dark';", "\n\t\t\t\t__sveltekit = {};\n\t\t\t"
	got := csp([]byte("<html><head><script>" + a + "</script></head><body><script>" + b + "</script>" +
		`<script type="module" src="/_app/x.js"></script></body></html>`))
	for _, s := range []string{a, b} {
		sum := sha256.Sum256([]byte(s))
		if h := "'sha256-" + base64.StdEncoding.EncodeToString(sum[:]) + "'"; !strings.Contains(got, h) {
			t.Errorf("no hash %s for %q in %s", h, s, got)
		}
	}
	if !strings.Contains(got, "frame-ancestors 'none'") || strings.Contains(got, "unsafe-eval") {
		t.Errorf("policy %s", got)
	}
}
