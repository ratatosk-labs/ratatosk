package oidcstub

import (
	"context"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"testing"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

const redirect = "http://app.test/auth/callback"

// login runs the browser half of the code flow and returns the code.
func login(t *testing.T, authURL string) (code, state string) {
	t.Helper()
	c := &http.Client{CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse }}
	resp, err := c.Get(authURL)
	if err != nil {
		t.Fatal(err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusFound {
		b, _ := io.ReadAll(resp.Body)
		t.Fatalf("authorize: %s: %s", resp.Status, b)
	}
	loc, _ := url.Parse(resp.Header.Get("Location"))
	return loc.Query().Get("code"), loc.Query().Get("state")
}

func setup(t *testing.T, o Options) (*oidc.Provider, *oauth2.Config) {
	_, srv := NewServer(t, o)
	ctx := context.Background()
	prov, err := oidc.NewProvider(ctx, srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	return prov, &oauth2.Config{
		ClientID: "ratatosk", ClientSecret: "secret", RedirectURL: redirect,
		Endpoint: prov.Endpoint(), Scopes: []string{oidc.ScopeOpenID, "profile", "email", "groups"},
	}
}

func TestCodeFlowWithGoOIDC(t *testing.T) {
	for _, u := range DefaultUsers {
		t.Run(u.Sub, func(t *testing.T) {
			prov, oc := setup(t, Options{ClientID: "ratatosk", ClientSecret: "secret", AutoLogin: u.Sub})
			ctx := context.Background()
			verifier := oauth2.GenerateVerifier()
			code, state := login(t, oc.AuthCodeURL("st", oidc.Nonce("n1"), oauth2.S256ChallengeOption(verifier)))
			if state != "st" {
				t.Errorf("state = %q", state)
			}
			tok, err := oc.Exchange(ctx, code, oauth2.VerifierOption(verifier))
			if err != nil {
				t.Fatal(err)
			}
			idt, err := prov.Verifier(&oidc.Config{ClientID: "ratatosk"}).Verify(ctx, tok.Extra("id_token").(string))
			if err != nil {
				t.Fatal(err)
			}
			var claims struct {
				Name   string   `json:"name"`
				Groups []string `json:"groups"`
			}
			idt.Claims(&claims)
			if idt.Subject != u.Sub || idt.Nonce != "n1" || claims.Name != u.Name || !slices.Equal(claims.Groups, u.Groups) {
				t.Errorf("id token: sub %q nonce %q claims %+v", idt.Subject, idt.Nonce, claims)
			}
			info, err := prov.UserInfo(ctx, oauth2.StaticTokenSource(tok))
			if err != nil || info.Subject != u.Sub {
				t.Errorf("userinfo: %v %+v", err, info)
			}

			if _, err := oc.Exchange(ctx, code, oauth2.VerifierOption(verifier)); err == nil {
				t.Error("code accepted twice")
			}
		})
	}
}

func TestRejectsBadPKCEAndSecret(t *testing.T) {
	_, oc := setup(t, Options{ClientID: "ratatosk", ClientSecret: "secret", AutoLogin: "admin"})
	ctx := context.Background()

	code, _ := login(t, oc.AuthCodeURL("s", oauth2.S256ChallengeOption(oauth2.GenerateVerifier())))
	if _, err := oc.Exchange(ctx, code, oauth2.VerifierOption(oauth2.GenerateVerifier())); err == nil || !strings.Contains(err.Error(), "PKCE") {
		t.Errorf("wrong verifier: %v", err)
	}

	v := oauth2.GenerateVerifier()
	code, _ = login(t, oc.AuthCodeURL("s", oauth2.S256ChallengeOption(v)))
	bad := *oc
	bad.ClientSecret = "nope"
	if _, err := bad.Exchange(ctx, code, oauth2.VerifierOption(v)); err == nil {
		t.Error("wrong client secret accepted")
	}

	resp, err := http.Get(oc.AuthCodeURL("s")) // no PKCE
	if err != nil {
		t.Fatal(err)
	}
	resp.Body.Close()
	if resp.StatusCode != http.StatusBadRequest {
		t.Errorf("authorize without PKCE: %s", resp.Status)
	}
}

func TestPickerListsUsers(t *testing.T) {
	_, oc := setup(t, Options{ClientID: "ratatosk"})
	resp, err := http.Get(oc.AuthCodeURL("s", oauth2.S256ChallengeOption(oauth2.GenerateVerifier())))
	if err != nil {
		t.Fatal(err)
	}
	body, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	for _, u := range DefaultUsers {
		if !strings.Contains(string(body), "user="+u.Sub) {
			t.Errorf("picker misses %s", u.Sub)
		}
	}
}
