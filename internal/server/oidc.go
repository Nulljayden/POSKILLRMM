package server

import (
	"context"
	"database/sql"
	"fmt"
	"log"
	"net/http"
	"net/url"
	"strings"
	"sync"
	"time"

	"github.com/coreos/go-oidc/v3/oidc"
	"golang.org/x/oauth2"
)

// SSOProvider is an OpenID Connect provider (Entra ID / Azure AD, Google,
// Okta, Authentik, Keycloak, Auth0, JumpCloud, ...).
type SSOProvider struct {
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Enabled        bool    `json:"enabled"`
	Issuer         string  `json:"issuer"`
	ClientID       string  `json:"client_id"`
	ClientSecret   string  `json:"client_secret,omitempty"` // encrypted at rest
	Scopes         string  `json:"scopes"`
	UsernameClaim  string  `json:"username_claim"` // preferred_username | email | upn | sub
	GroupsClaim    string  `json:"groups_claim"`   // groups | roles
	AutoCreate     bool    `json:"auto_create"`
	DefaultGroups  []int64 `json:"default_groups"`
	SuperadminVals string  `json:"superadmin_values"` // comma separated group claim values granting superadmin
	AllowedDomains string  `json:"allowed_domains"`   // comma separated email domains, empty = any
}

type oidcState struct {
	provider, verifier, nonce, redirect string
	exp                                 time.Time
}

type oidcManager struct {
	s      *Server
	mu     sync.Mutex
	cache  map[string]*oidc.Provider
	states map[string]oidcState
}

func newOIDCManager(s *Server) *oidcManager {
	return &oidcManager{s: s, cache: map[string]*oidc.Provider{}, states: map[string]oidcState{}}
}

func (s *Server) ssoProviders() []SSOProvider {
	var ps []SSOProvider
	s.getSetting("sso", &ps)
	return ps
}

func (m *oidcManager) provider(ctx context.Context, p SSOProvider) (*oidc.Provider, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	key := p.ID + "|" + p.Issuer
	if pr, ok := m.cache[key]; ok {
		return pr, nil
	}
	pr, err := discoverIssuer(ctx, p.Issuer)
	if err != nil {
		return nil, err
	}
	m.cache[key] = pr
	return pr, nil
}

// discoverIssuer runs OIDC discovery. Providers differ on whether the issuer
// ends with "/" (Authentik does, most don't) and go-oidc requires an exact
// match, so try the URL as entered, then with / without the trailing slash.
func discoverIssuer(ctx context.Context, issuer string) (*oidc.Provider, error) {
	issuer = strings.TrimSpace(issuer)
	tries := []string{issuer}
	if strings.HasSuffix(issuer, "/") {
		tries = append(tries, strings.TrimRight(issuer, "/"))
	} else {
		tries = append(tries, issuer+"/")
	}
	var firstErr error
	for _, iss := range tries {
		pr, err := oidc.NewProvider(ctx, iss)
		if err == nil {
			return pr, nil
		}
		if firstErr == nil {
			firstErr = err
		}
	}
	return nil, firstErr
}

// ssoFail sends the browser back to the login page with a readable message
// (an error status would be replaced by the reverse proxy's own error page).
func ssoFail(w http.ResponseWriter, r *http.Request, msg string) {
	log.Printf("SSO login failed: %s", msg)
	http.Redirect(w, r, "/#/login?error="+url.QueryEscape("Single sign-on failed: "+msg), http.StatusFound)
}

func (s *Server) handleSSOTest(w http.ResponseWriter, r *http.Request, p *Principal) error {
	var req struct {
		Issuer string `json:"issuer"`
	}
	if err := readJSON(r, &req); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	pr, err := discoverIssuer(ctx, req.Issuer)
	if err != nil {
		return errStatus(422, "discovery failed: %v", err)
	}
	var claims struct {
		Issuer string `json:"issuer"`
	}
	pr.Claims(&claims)
	ep := pr.Endpoint()
	writeJSON(w, map[string]string{"issuer": claims.Issuer, "authorization_endpoint": ep.AuthURL, "token_endpoint": ep.TokenURL})
	return nil
}

func (m *oidcManager) invalidate() {
	m.mu.Lock()
	m.cache = map[string]*oidc.Provider{}
	m.mu.Unlock()
}

func (s *Server) findProvider(id string) (SSOProvider, bool) {
	for _, p := range s.ssoProviders() {
		if p.ID == id && p.Enabled {
			return p, true
		}
	}
	return SSOProvider{}, false
}

func (s *Server) oauthConfig(ctx context.Context, p SSOProvider, origin string) (*oauth2.Config, *oidc.Provider, error) {
	pr, err := s.oidc.provider(ctx, p)
	if err != nil {
		return nil, nil, err
	}
	secret, _ := s.decrypt(p.ClientSecret)
	scopes := strings.Fields(strings.ReplaceAll(p.Scopes, ",", " "))
	if len(scopes) == 0 {
		scopes = []string{oidc.ScopeOpenID, "profile", "email"}
	}
	hasOpenID := false
	for _, sc := range scopes {
		if sc == "openid" {
			hasOpenID = true
		}
	}
	if !hasOpenID {
		scopes = append([]string{"openid"}, scopes...)
	}
	return &oauth2.Config{
		ClientID:     p.ClientID,
		ClientSecret: secret,
		Endpoint:     pr.Endpoint(),
		RedirectURL:  origin + "/api/auth/sso/" + p.ID + "/callback",
		Scopes:       scopes,
	}, pr, nil
}

func (s *Server) handleAuthProviders(w http.ResponseWriter, r *http.Request) {
	out := []map[string]string{}
	for _, p := range s.ssoProviders() {
		if p.Enabled {
			out = append(out, map[string]string{"id": p.ID, "name": p.Name})
		}
	}
	var g struct {
		Local bool   `json:"local_login"`
		Site  string `json:"site_name"`
	}
	g.Local = true
	s.getSetting("general", &g)
	writeJSON(w, map[string]any{"sso": out, "local": g.Local, "site_name": g.Site})
}

func (s *Server) handleSSOStart(w http.ResponseWriter, r *http.Request) {
	p, ok := s.findProvider(r.PathValue("id"))
	if !ok {
		ssoFail(w, r, "this provider is unknown or disabled")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 15*time.Second)
	defer cancel()
	origin := s.requestOrigin(r)
	oc, _, err := s.oauthConfig(ctx, p, origin)
	if err != nil {
		ssoFail(w, r, "could not reach the identity provider ("+err.Error()+")")
		return
	}
	state, nonce, verifier := randToken(24), randToken(24), oauth2.GenerateVerifier()
	s.oidc.mu.Lock()
	for k, v := range s.oidc.states {
		if time.Now().After(v.exp) {
			delete(s.oidc.states, k)
		}
	}
	s.oidc.states[state] = oidcState{provider: p.ID, verifier: verifier, nonce: nonce, redirect: origin, exp: time.Now().Add(10 * time.Minute)}
	s.oidc.mu.Unlock()
	http.Redirect(w, r, oc.AuthCodeURL(state, oidc.Nonce(nonce), oauth2.S256ChallengeOption(verifier)), http.StatusFound)
}

func (s *Server) handleSSOCallback(w http.ResponseWriter, r *http.Request) {
	fail := func(msg string) { ssoFail(w, r, msg) }
	if e := r.URL.Query().Get("error"); e != "" {
		fail(e + ": " + r.URL.Query().Get("error_description"))
		return
	}
	stateKey := r.URL.Query().Get("state")
	s.oidc.mu.Lock()
	st, ok := s.oidc.states[stateKey]
	delete(s.oidc.states, stateKey)
	s.oidc.mu.Unlock()
	if !ok || time.Now().After(st.exp) || st.provider != r.PathValue("id") {
		fail("invalid or expired login state")
		return
	}
	p, ok := s.findProvider(st.provider)
	if !ok {
		fail("provider disabled")
		return
	}
	ctx, cancel := context.WithTimeout(r.Context(), 20*time.Second)
	defer cancel()
	oc, pr, err := s.oauthConfig(ctx, p, st.redirect)
	if err != nil {
		fail(err.Error())
		return
	}
	tok, err := oc.Exchange(ctx, r.URL.Query().Get("code"), oauth2.VerifierOption(st.verifier))
	if err != nil {
		fail("token exchange failed")
		return
	}
	raw, _ := tok.Extra("id_token").(string)
	idt, err := pr.Verifier(&oidc.Config{ClientID: p.ClientID}).Verify(ctx, raw)
	if err != nil {
		fail("invalid id_token")
		return
	}
	if idt.Nonce != st.nonce {
		fail("nonce mismatch")
		return
	}
	claims := map[string]any{}
	idt.Claims(&claims)
	// merge userinfo (some IdPs only put groups/email there)
	if ui, err := pr.UserInfo(ctx, oauth2.StaticTokenSource(tok)); err == nil {
		extra := map[string]any{}
		ui.Claims(&extra)
		for k, v := range extra {
			if _, ok := claims[k]; !ok {
				claims[k] = v
			}
		}
	}
	cs := func(k string) string { v, _ := claims[k].(string); return v }
	uclaim := p.UsernameClaim
	if uclaim == "" {
		uclaim = "preferred_username"
	}
	username := cs(uclaim)
	if username == "" {
		username = cs("email")
	}
	if username == "" {
		username = idt.Subject
	}
	email := cs("email")
	if p.AllowedDomains != "" {
		okDomain := false
		for _, d := range strings.Split(p.AllowedDomains, ",") {
			if d = strings.TrimSpace(strings.ToLower(d)); d != "" && strings.HasSuffix(strings.ToLower(email), "@"+d) {
				okDomain = true
			}
		}
		if !okDomain {
			fail("email domain not allowed")
			return
		}
	}
	gclaim := p.GroupsClaim
	if gclaim == "" {
		gclaim = "groups"
	}
	var groups []string
	switch v := claims[gclaim].(type) {
	case []any:
		for _, x := range v {
			groups = append(groups, fmt.Sprint(x))
		}
	case string:
		groups = strings.Split(v, ",")
	}
	src := "oidc:" + p.ID
	var uid int64
	var disabled int
	err = s.db.QueryRow(`SELECT id,disabled FROM users WHERE auth_source=? AND external_id=?`, src, idt.Subject).Scan(&uid, &disabled)
	if err == sql.ErrNoRows {
		// Link an account an admin pre-created for this provider (same username, never signed in yet).
		// An account that already belongs to another SSO user is never taken over by username.
		err = s.db.QueryRow(`SELECT id,disabled FROM users WHERE username=? AND auth_source=? AND COALESCE(external_id,'')=''`, username, src).Scan(&uid, &disabled)
		if err == nil {
			s.db.Exec(`UPDATE users SET external_id=? WHERE id=?`, idt.Subject, uid)
		}
	}
	if err == sql.ErrNoRows {
		if !p.AutoCreate {
			fail("no account for " + username + " — ask an administrator")
			return
		}
		uname := username
		var n int
		s.db.QueryRow(`SELECT COUNT(*) FROM users WHERE username=?`, uname).Scan(&n)
		if n > 0 {
			uname = username + "@" + p.ID
		}
		res, err := s.db.Exec(`INSERT INTO users(username,display_name,email,auth_source,external_id,created_at) VALUES(?,?,?,?,?,?)`,
			uname, cs("name"), email, src, idt.Subject, now())
		if err != nil {
			fail("could not create user")
			return
		}
		uid, _ = res.LastInsertId()
		for _, g := range p.DefaultGroups {
			s.db.Exec(`INSERT OR IGNORE INTO user_group_members(user_id,group_id) VALUES(?,?)`, uid, g)
		}
	} else if err != nil {
		fail("database error")
		return
	}
	if disabled == 1 {
		fail("account disabled")
		return
	}
	s.db.Exec(`UPDATE users SET display_name=COALESCE(NULLIF(?,''),display_name), email=COALESCE(NULLIF(?,''),email) WHERE id=?`, cs("name"), email, uid)
	s.syncSSOGroups(uid, groups, p)
	s.invalidatePrincipals()
	s.createSession(w, r, uid, false)
	s.audit(r, &Principal{UserID: uid, Username: username}, "login.sso", username, p.Name)
	http.Redirect(w, r, "/", http.StatusFound)
}

// syncSSOGroups maps IdP group claim values onto user groups that have an SSO mapping.
func (s *Server) syncSSOGroups(uid int64, claimGroups []string, p SSOProvider) {
	have := map[string]bool{}
	for _, g := range claimGroups {
		have[strings.ToLower(strings.TrimSpace(g))] = true
	}
	rows, err := s.db.Query(`SELECT id, sso_mapping FROM user_groups WHERE sso_mapping<>''`)
	if err == nil {
		type m struct {
			id   int64
			vals string
		}
		var ms []m
		for rows.Next() {
			var x m
			rows.Scan(&x.id, &x.vals)
			ms = append(ms, x)
		}
		rows.Close()
		for _, x := range ms {
			member := false
			for _, v := range strings.Split(x.vals, ",") {
				if have[strings.ToLower(strings.TrimSpace(v))] {
					member = true
				}
			}
			if member {
				s.db.Exec(`INSERT OR IGNORE INTO user_group_members(user_id,group_id) VALUES(?,?)`, uid, x.id)
			} else {
				s.db.Exec(`DELETE FROM user_group_members WHERE user_id=? AND group_id=?`, uid, x.id)
			}
		}
	}
	if p.SuperadminVals != "" {
		super := 0
		for _, v := range strings.Split(p.SuperadminVals, ",") {
			if have[strings.ToLower(strings.TrimSpace(v))] {
				super = 1
			}
		}
		s.db.Exec(`UPDATE users SET is_superadmin=? WHERE id=?`, super, uid)
	}
}
