// Command oidcstub runs the development OIDC provider (see package oidcstub).
package main

import (
	"flag"
	"log"
	"net/http"

	"ratatosk/test/oidcstub"
)

func main() {
	listen := flag.String("listen", "127.0.0.1:5556", "listen address")
	issuer := flag.String("issuer", "http://localhost:5556", "issuer URL (must match how clients reach it)")
	clientID := flag.String("client-id", "ratatosk-dev", "accepted client_id")
	secret := flag.String("client-secret", "ratatosk-dev-secret", "accepted client secret")
	auto := flag.String("auto-login", "", "log in as this user without the picker (admin, viewer, outsider)")
	flag.Parse()

	p, err := oidcstub.New(*issuer, oidcstub.Options{ClientID: *clientID, ClientSecret: *secret, AutoLogin: *auto})
	if err != nil {
		log.Fatal(err)
	}
	log.Printf("oidc stub: issuer %s, client %s, listening on %s", *issuer, *clientID, *listen)
	log.Fatal(http.ListenAndServe(*listen, p))
}
