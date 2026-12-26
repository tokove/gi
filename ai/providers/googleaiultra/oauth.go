package googleaiultra

import (
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"slices"
	"strings"
	"time"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/internal/device"
	"github.com/tokove/gi/ai/internal/oauth"
)

const (
	tokenURL   = "https://oauth2.googleapis.com/token"
	quotaScope = "https://www.googleapis.com/auth/generative-language.peruserquota"
)

// OAuth uses the host's registered Google desktop client for login and refresh.
// Set Interaction.CallbackBaseURL to the host's loopback HTTP origin with port.
// The host presents the Google Unpaid Services notice alongside the login URL.
// The credential store must retain the private DPoP key across refreshes.
func OAuth(clientID, clientSecret string, client *http.Client) auth.OAuthProvider {
	app := googleClient{clientID, clientSecret, device.Client(client)}
	return auth.OAuthProvider{
		Login:   app.login,
		Refresh: app.refresh,
		ToAuth: func(ctx context.Context, c auth.Credential) (auth.RequestCredentials, error) {
			if c.ClientID != "" && c.ClientID != clientID {
				return auth.RequestCredentials{}, errors.New("google-ai-ultra: OAuth client changed")
			}
			return auth.RequestCredentials{Headers: http.Header{"Authorization": {"Bearer " + c.Access}}}, ctx.Err()
		},
	}
}

type googleClient struct {
	id, secret string
	client     *http.Client
}

func (a googleClient) login(ctx context.Context, in auth.Interaction) (auth.Credential, error) {
	if a.id == "" || a.secret == "" {
		return auth.Credential{}, errors.New("google-ai-ultra: missing OAuth client credentials")
	}
	redirect, err := oauth.Loopback(in.CallbackBaseURL, "/oauth2callback")
	if err != nil {
		return auth.Credential{}, err
	}
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	cfg := oauth2.Config{
		ClientID: a.id, RedirectURL: redirect,
		Endpoint: oauth2.Endpoint{AuthURL: "https://accounts.google.com/o/oauth2/v2/auth"},
		Scopes:   []string{"openid", "email", "profile", quotaScope},
	}
	verifier, nonce := oauth2.GenerateVerifier(), oauth2.GenerateVerifier()
	code, err := oauth.Authorize(ctx, in, cfg, verifier, oauth2.SetAuthURLParam("nonce", nonce))
	if err != nil {
		return auth.Credential{}, err
	}
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return auth.Credential{}, err
	}
	der, err := x509.MarshalECPrivateKey(key)
	if err != nil {
		return auth.Credential{}, err
	}
	if in.HTTPClient != nil {
		a.client = device.Client(in.HTTPClient)
	}
	// Google requires the hash of the decoded single-use code as proof ID.
	digest := sha256.Sum256([]byte(code))
	form := url.Values{
		"grant_type": {"authorization_code"}, "code": {code},
		"code_verifier": {verifier}, "redirect_uri": {redirect},
	}
	result, err := a.token(ctx, form, key, encode(digest[:]), "", time.Now())
	if err != nil {
		return auth.Credential{}, err
	}
	if !result.valid() || result.Refresh == "" || !slices.Contains(strings.Fields(result.Scope), quotaScope) ||
		!validIdentity(result.ID, nonce, a.id) {
		return auth.Credential{}, errors.New("google-ai-ultra: invalid OAuth grant or identity")
	}
	return auth.Credential{
		Type: auth.OAuth, ClientID: a.id, Access: result.Access, Refresh: result.Refresh,
		Expires: result.expiry(), DPoPKey: encode(der),
	}, nil
}

// Only inspect an ID token obtained directly from the fixed TLS token endpoint.
func validIdentity(id, nonce, clientID string) bool {
	parts := strings.Split(id, ".")
	if len(parts) != 3 {
		return false
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	var claims struct {
		Iss, Aud, Nonce string
		Exp             int64
	}
	return err == nil && json.Unmarshal(payload, &claims) == nil &&
		(claims.Iss == "https://accounts.google.com" || claims.Iss == "accounts.google.com") &&
		claims.Aud == clientID && claims.Nonce == nonce && claims.Exp > time.Now().Unix()-60
}

func (a googleClient) refresh(ctx context.Context, c auth.Credential) (auth.Credential, error) {
	invalid := errors.New("google-ai-ultra: sign in again")
	if c.ClientID != a.id || c.Refresh == "" || a.id == "" || a.secret == "" {
		return auth.Credential{}, invalid
	}
	der, err := base64.RawURLEncoding.DecodeString(c.DPoPKey)
	if err != nil {
		return auth.Credential{}, invalid
	}
	key, err := x509.ParseECPrivateKey(der)
	if err != nil || key.Curve != elliptic.P256() {
		return auth.Credential{}, invalid
	}
	form := url.Values{"grant_type": {"refresh_token"}, "refresh_token": {c.Refresh}}
	var serverTime time.Time
	// Only retry a rejected proof. A transport failure may have already rotated
	// the token, so it must be returned to the host without replay.
	for attempt := 0; attempt < 3; attempt++ {
		issued := serverTime
		if issued.IsZero() {
			issued = time.Now()
		}
		result, err := a.token(ctx, form, key, oauth2.GenerateVerifier(), c.DPoPNonce, issued)
		if err != nil {
			return auth.Credential{}, err
		}
		if result.valid() {
			c.Access = result.Access
			c.Expires = result.expiry()
			if result.Refresh != "" {
				c.Refresh = result.Refresh
			}
			if result.nonce != "" {
				c.DPoPNonce = result.nonce
			}
			return c, nil
		}
		switch {
		case result.Error == "use_dpop_nonce" && result.nonce != "" && result.nonce != c.DPoPNonce:
			c.DPoPNonce = result.nonce
		case result.Error == "invalid_dpop_proof" && serverTime.IsZero() && !result.date.IsZero():
			serverTime = result.date
		case result.Error == "invalid_grant" || result.Error == "unauthorized_client":
			return auth.Credential{}, invalid
		default:
			return auth.Credential{}, fmt.Errorf("google-ai-ultra: refresh failed (HTTP %d)", result.status)
		}
	}
	return auth.Credential{}, errors.New("google-ai-ultra: proof rejected")
}

type tokenResult struct {
	Access       string `json:"access_token"`
	Refresh      string `json:"refresh_token"`
	ID           string `json:"id_token"`
	Lifetime     *int64 `json:"expires_in"`
	Scope, Error string
	status       int
	nonce        string
	date         time.Time
}

func (r tokenResult) valid() bool {
	return r.status == http.StatusOK && r.Error == "" && r.Access != "" &&
		(r.Lifetime == nil || *r.Lifetime > 0 && *r.Lifetime <= int64((1<<63-1)/time.Second))
}
func (r tokenResult) expiry() time.Time {
	seconds := int64(3599)
	if r.Lifetime != nil {
		seconds = *r.Lifetime
	}
	return time.Now().Add(time.Duration(seconds) * time.Second)
}

func (a googleClient) token(ctx context.Context, form url.Values, key *ecdsa.PrivateKey, jti, nonce string, issued time.Time) (tokenResult, error) {
	var result tokenResult
	proof, err := signProof(key, jti, nonce, issued)
	if err != nil {
		return result, err
	}
	form.Set("client_id", a.id)
	form.Set("client_secret", a.secret)
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, tokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return result, err
	}
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	req.Header.Set("Accept", "application/json")
	req.Header.Set("DPoP", proof)
	res, err := a.client.Do(req)
	if err != nil {
		return result, err
	}
	defer res.Body.Close()
	data, err := io.ReadAll(io.LimitReader(res.Body, (1<<20)+1))
	if err != nil {
		return result, err
	}
	if len(data) > 1<<20 || json.Unmarshal(data, &result) != nil {
		return result, errors.New("google-ai-ultra: invalid token response")
	}
	result.status = res.StatusCode
	result.nonce = res.Header.Get("DPoP-Nonce")
	result.date, _ = http.ParseTime(res.Header.Get("Date"))
	return result, ctx.Err()
}

func encode(b []byte) string { return base64.RawURLEncoding.EncodeToString(b) }

func signProof(key *ecdsa.PrivateKey, jti, nonce string, issued time.Time) (string, error) {
	header := map[string]any{
		"typ": "dpop+jwt", "alg": "ES256",
		"jwk": map[string]string{
			"kty": "EC", "crv": "P-256",
			"x": encode(key.X.FillBytes(make([]byte, 32))),
			"y": encode(key.Y.FillBytes(make([]byte, 32))),
		},
	}
	claims := map[string]any{"htm": "POST", "htu": tokenURL, "iat": issued.Unix(), "jti": jti}
	if nonce != "" {
		claims["nonce"] = nonce
	}
	h, err := json.Marshal(header)
	if err != nil {
		return "", err
	}
	c, err := json.Marshal(claims)
	if err != nil {
		return "", err
	}
	input := encode(h) + "." + encode(c)
	digest := sha256.Sum256([]byte(input))
	r, s, err := ecdsa.Sign(rand.Reader, key, digest[:])
	if err != nil {
		return "", err
	}
	// JOSE uses two fixed-width integers, not an ASN.1 sequence.
	var sig [64]byte
	r.FillBytes(sig[:32])
	s.FillBytes(sig[32:])
	return input + "." + encode(sig[:]), nil
}
