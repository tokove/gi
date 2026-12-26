package providers_test

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"math/big"
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai"
	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/providers/googleaiultra"
	"github.com/tokove/gi/ai/providers/radius"
)

func TestRadiusOAuth(t *testing.T) {
	ctx := context.Background()
	exchanges := 0
	var challenge string
	c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		if r.URL.Host != "radius.pi.dev" {
			t.Fatal("unexpected OAuth host")
		}
		switch r.URL.Path {
		case "/v1/oauth":
			return oauthResponse(200, `{"authorizationEndpoint":"https://login.example/authorize","tokenEndpoint":"https://other.example/token"}`), nil
		case "/v1/oauth/token":
			exchanges++
			if r.FormValue("client_id") != "pi-gateway" {
				t.Fatal("missing client")
			}
			switch r.FormValue("grant_type") {
			case "authorization_code":
				if r.FormValue("code") != "a/b" || r.FormValue("redirect_uri") != "http://127.0.0.1:9090/oauth/callback" || oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) != challenge {
					t.Fatal("bad code exchange")
				}
				return oauthResponse(200, `{"access_token":"first","refresh_token":"refresh","expires_in":3600}`), nil
			case "refresh_token":
				if r.FormValue("refresh_token") != "refresh" {
					t.Fatal("wrong refresh token")
				}
				return oauthResponse(200, `{"access_token":"second","refresh_token":"rotated","expires_in":3600}`), nil
			}
		}
		t.Fatal("unexpected OAuth request")
		return nil, nil
	})}
	ms := ai.NewModels()
	p := radius.New()
	p.OAuth = radius.OAuth(c)
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	in := auth.Interaction{CallbackBaseURL: "http://127.0.0.1:9090", Authorize: func(_ context.Context, s string) (string, error) {
		u, err := url.Parse(s)
		if err != nil || u.Host != "login.example" {
			t.Fatal("discovery failed")
		}
		q := u.Query()
		challenge = q.Get("code_challenge")
		if challenge == "" || q.Get("handoff") != "url" || q.Get("scope") != "gateway offline_access" {
			t.Fatal("missing authorization parameters")
		}
		return q.Get("redirect_uri") + "?code=a%2Fb&state=" + q.Get("state"), nil
	}}
	cred, err := ms.Login(ctx, p.ID, auth.OAuth, in)
	if err != nil || cred.Gateway != "https://radius.pi.dev" || cred.Access != "first" {
		t.Fatal("login failed", err)
	}
	cred.Expires = time.Now()
	if _, err = ms.Credentials.Modify(ctx, p.ID, func(auth.Credential) (auth.Credential, error) { return cred, nil }); err != nil {
		t.Fatal(err)
	}
	got, err := ms.ResolveAuth(ctx, p.ID)
	if err != nil || got.APIKey != "second" || exchanges != 2 {
		t.Fatal("refresh failed", err)
	}
	saved, err := ms.Credentials.Read(ctx, p.ID)
	if err != nil || saved.Refresh != "rotated" {
		t.Fatal("rotation not saved")
	}
	saved.Gateway = "https://wrong.example"
	if _, err = p.OAuth.Refresh(ctx, saved); err == nil || exchanges != 2 {
		t.Fatal("foreign refresh credential sent")
	}
	if _, err = p.OAuth.ToAuth(ctx, saved); err == nil {
		t.Fatal("foreign bearer accepted")
	}
	in.Authorize = func(context.Context, string) (string, error) {
		return "http://127.0.0.1:9090/oauth/callback?code=x&state=invalid", nil
	}
	if _, err = ms.Login(ctx, p.ID, auth.OAuth, in); err == nil || exchanges != 2 {
		t.Fatal("accepted invalid callback")
	}
}

func TestRadiusDevice(t *testing.T) {
	var notified bool
	c := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		switch r.URL.Path {
		case "/v1/oauth/device":
			if r.FormValue("scope") != "gateway offline_access" {
				t.Fatal("scope")
			}
			return oauthResponse(200, `{"device_code":"device","user_code":"ABCD","verification_uri":"https://login.example/device","expires_in":60,"interval":1}`), nil
		case "/v1/oauth/token":
			if !notified || r.FormValue("device_code") != "device" {
				t.Fatal("missing device login")
			}
			return oauthResponse(200, `{"access_token":"ok","refresh_token":"refresh","expires_in":3600}`), nil
		}
		t.Fatal("unexpected request")
		return nil, nil
	})}
	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	cred, err := radius.New().OAuth.Login(ctx, auth.Interaction{HTTPClient: c, Notify: func(_ context.Context, d auth.DeviceCode) error {
		notified = d.UserCode == "ABCD" && d.VerificationURI == "https://login.example/device"
		return nil
	}})
	if err != nil || cred.Access != "ok" || !notified {
		t.Fatal("device login failed", err)
	}
}

type proofClaims struct {
	JTI, HTM, HTU, Nonce string
	IAT                  int64
}

func checkProof(t *testing.T, r *http.Request) (proofClaims, string) {
	t.Helper()
	parts := strings.Split(r.Header.Get("DPoP"), ".")
	if len(parts) != 3 {
		t.Fatal("missing proof")
	}
	decode := func(s string) []byte {
		v, err := base64.RawURLEncoding.DecodeString(s)
		if err != nil {
			t.Fatal("invalid base64url")
		}
		return v
	}
	var h struct {
		Typ, Alg string
		JWK      map[string]string
	}
	var claims proofClaims
	if json.Unmarshal(decode(parts[0]), &h) != nil || h.Typ != "dpop+jwt" || h.Alg != "ES256" || len(h.JWK) != 4 || h.JWK["d"] != "" || h.JWK["crv"] != "P-256" || h.JWK["kty"] != "EC" {
		t.Fatal("invalid proof header")
	}
	if json.Unmarshal(decode(parts[1]), &claims) != nil || claims.HTU != r.URL.String() || claims.HTM != "POST" || claims.JTI == "" {
		t.Fatal("invalid proof claims")
	}
	pub := ecdsa.PublicKey{Curve: elliptic.P256(), X: new(big.Int).SetBytes(decode(h.JWK["x"])), Y: new(big.Int).SetBytes(decode(h.JWK["y"]))}
	sig := decode(parts[2])
	hash := sha256.Sum256([]byte(parts[0] + "." + parts[1]))
	if len(sig) != 64 || !ecdsa.Verify(&pub, hash[:], new(big.Int).SetBytes(sig[:32]), new(big.Int).SetBytes(sig[32:])) {
		t.Fatal("invalid proof signature")
	}
	return claims, parts[0]
}

func TestGoogleUltraLoginAndRefresh(t *testing.T) {
	ctx := context.Background()
	var nonce, challenge, public string
	const scope = "https://www.googleapis.com/auth/generative-language.peruserquota"
	serverTime := time.Unix(1700000000, 0).UTC()
	calls := 0
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		calls++
		if r.URL.String() != "https://oauth2.googleapis.com/token" || r.FormValue("client_id") != "app" || r.FormValue("client_secret") != "test" {
			t.Fatal("wrong OAuth client")
		}
		proof, key := checkProof(t, r)
		if calls == 1 {
			public = key
			hash := sha256.Sum256([]byte("4/abc"))
			if proof.JTI != base64.RawURLEncoding.EncodeToString(hash[:]) || r.FormValue("code") != "4/abc" || challenge != oauth2.S256ChallengeFromVerifier(r.FormValue("code_verifier")) {
				t.Fatal("bad exchange")
			}
			claims, _ := json.Marshal(map[string]any{"nonce": nonce, "iss": "accounts.google.com", "aud": "app", "exp": time.Now().Add(time.Hour).Unix()})
			data, _ := json.Marshal(map[string]any{"id_token": "e30." + base64.RawURLEncoding.EncodeToString(claims) + ".x", "scope": scope, "access_token": "a", "refresh_token": "r", "expires_in": 120})
			res := oauthResponse(200, string(data))
			res.Header.Set("DPoP-Nonce", "exchange-only")
			return res, nil
		}
		if public != key || r.FormValue("refresh_token") != "r" {
			t.Fatal("changed proof key or credential")
		}
		switch calls {
		case 2:
			if proof.Nonce != "" {
				t.Fatal("reused exchange nonce")
			}
			res := oauthResponse(400, `{"error":"use_dpop_nonce"}`)
			res.Header.Set("DPoP-Nonce", "fresh")
			return res, nil
		case 3:
			if proof.Nonce != "fresh" {
				t.Fatal("missing nonce")
			}
			res := oauthResponse(400, `{"error":"invalid_dpop_proof"}`)
			res.Header.Set("Date", serverTime.Format(http.TimeFormat))
			return res, nil
		case 4:
			if proof.Nonce != "fresh" || proof.IAT != serverTime.Unix() {
				t.Fatal("clock challenge ignored")
			}
			return oauthResponse(200, `{"access_token":"new","expires_in":3600}`), nil
		default:
			return nil, errors.New("transport failure")
		}
	})}
	ms := ai.NewModels()
	p := googleaiultra.New()
	p.OAuth = googleaiultra.OAuth("app", "test", client)
	if err := ms.SetProvider(p); err != nil {
		t.Fatal(err)
	}
	in := auth.Interaction{CallbackBaseURL: "http://127.0.0.1:9876", Authorize: func(_ context.Context, s string) (string, error) {
		u, err := url.Parse(s)
		if err != nil || u.Host != "accounts.google.com" {
			t.Fatal("unexpected host")
		}
		q := u.Query()
		challenge, nonce = q.Get("code_challenge"), q.Get("nonce")
		if nonce == "" || challenge == "" || !strings.Contains(q.Get("scope"), scope) {
			t.Fatal("missing login parameters")
		}
		return q.Get("redirect_uri") + "?code=4%2Fabc&state=" + q.Get("state"), nil
	}}
	cred, err := ms.Login(ctx, p.ID, auth.OAuth, in)
	if err != nil || cred.DPoPKey == "" || cred.DPoPNonce != "" {
		t.Fatal("login failed", err)
	}
	got, err := ms.ResolveAuth(ctx, p.ID)
	if err != nil || got.Headers.Get("Authorization") != "Bearer new" || len(got.Headers) != 1 || calls != 4 {
		t.Fatal("refresh failed", err)
	}
	saved, err := ms.Credentials.Read(ctx, p.ID)
	if err != nil || saved.DPoPKey != cred.DPoPKey || saved.DPoPNonce != "fresh" || saved.Refresh != "r" {
		t.Fatal("lost key or nonce")
	}
	if _, err = p.OAuth.Refresh(ctx, saved); err == nil || calls != 5 {
		t.Fatal("retried transport error")
	}
	saved.DPoPKey = "invalid"
	if _, err = p.OAuth.Refresh(ctx, saved); err == nil || calls != 5 {
		t.Fatal("sent invalid key")
	}
	in.Authorize = func(_ context.Context, s string) (string, error) {
		u, _ := url.Parse(s)
		return u.Query().Get("redirect_uri") + "?state=bad&code=no", nil
	}
	if _, err = ms.Login(ctx, p.ID, auth.OAuth, in); err == nil || calls != 5 {
		t.Fatal("exchanged under bad state")
	}
	in.CallbackBaseURL = "http://example.org:9876"
	if _, err = ms.Login(ctx, p.ID, auth.OAuth, in); err == nil || calls != 5 {
		t.Fatal("non-loopback callback")
	}
}
