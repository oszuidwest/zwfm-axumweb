// SPDX-License-Identifier: GPL-2.0-only

// Package entra imitates the login of Microsoft Entra ID, for tests and for trying
// the page without a real account.
package entra

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sync"
	"time"
)

// The application that Entra knows.
const (
	Tenant       = "00000000-0000-0000-0000-000000000001"
	ClientID     = "00000000-0000-0000-0000-000000000002"
	ClientSecret = "secret-of-the-lab"
)

// Person is somebody with an account.
type Person struct{ ID, Name, Account string }

// Entra is a login that asks nothing: Next is who logs in.
type Entra struct {
	URL string

	mu     sync.Mutex
	next   Person
	change func(claims map[string]any)
	codes  map[string]grant
	server *httptest.Server
}

type grant struct {
	person   Person
	question url.Values
}

// Start serves on a free local port.
func Start() *Entra {
	e := &Entra{codes: map[string]grant{}}
	mux := http.NewServeMux()
	mux.HandleFunc("GET /"+Tenant+"/oauth2/v2.0/authorize", e.authorize)
	mux.HandleFunc("POST /"+Tenant+"/oauth2/v2.0/token", e.token)
	e.server = httptest.NewServer(mux)
	e.URL = e.server.URL
	return e
}

// Close stops serving.
func (e *Entra) Close() { e.server.Close() }

// Next sets who logs in from now on.
func (e *Entra) Next(p Person) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.next = p
}

// Change sets a function that spoils the claims of the ID tokens from now on.
func (e *Entra) Change(f func(claims map[string]any)) {
	e.mu.Lock()
	defer e.mu.Unlock()
	e.change = f
}

func (e *Entra) authorize(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	back, err := url.Parse(q.Get("redirect_uri"))
	if err != nil || q.Get("client_id") != ClientID || q.Get("response_type") != "code" || q.Get("code_challenge_method") != "S256" {
		http.Error(w, "bad request", http.StatusBadRequest)
		return
	}
	code := rand.Text()
	e.mu.Lock()
	e.codes[code] = grant{e.next, q}
	e.mu.Unlock()
	back.RawQuery = url.Values{"code": {code}, "state": {q.Get("state")}}.Encode()
	http.Redirect(w, r, back.String(), http.StatusFound) //nolint:gosec // like the real one, which knows the addresses
}

func (e *Entra) token(w http.ResponseWriter, r *http.Request) {
	w.Header().Set("Content-Type", "application/json")
	e.mu.Lock()
	defer e.mu.Unlock()
	code := r.PostFormValue("code")
	g, ok := e.codes[code]
	delete(e.codes, code) // a code works once
	challenge := sha256.Sum256([]byte(r.PostFormValue("code_verifier")))
	if !ok || r.PostFormValue("client_id") != ClientID || r.PostFormValue("client_secret") != ClientSecret ||
		r.PostFormValue("grant_type") != "authorization_code" || r.PostFormValue("redirect_uri") != g.question.Get("redirect_uri") ||
		base64.RawURLEncoding.EncodeToString(challenge[:]) != g.question.Get("code_challenge") {
		w.WriteHeader(http.StatusBadRequest)
		_ = json.NewEncoder(w).Encode(map[string]string{"error": "invalid_grant", "error_description": "refused by the lab"})
		return
	}
	claims := map[string]any{
		"iss": e.URL + "/" + Tenant + "/v2.0", "aud": ClientID, "exp": time.Now().Add(time.Hour).Unix(),
		"nonce": g.question.Get("nonce"), "oid": g.person.ID, "name": g.person.Name, "preferred_username": g.person.Account,
	}
	if e.change != nil {
		e.change(claims)
	}
	body, _ := json.Marshal(claims) // maps of plain values cannot fail
	token := "e30." + base64.RawURLEncoding.EncodeToString(body) + ".none"
	_ = json.NewEncoder(w).Encode(map[string]string{"token_type": "Bearer", "id_token": token})
}
