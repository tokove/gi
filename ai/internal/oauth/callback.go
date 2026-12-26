// Package oauth validates browser callbacks for host-managed loopback logins.
package oauth

import (
	"context"
	"errors"
	"net/url"
	"strconv"
	"strings"

	"golang.org/x/oauth2"

	"github.com/tokove/gi/ai/auth"
)

// Loopback builds a callback on a host-owned loopback HTTP origin.
func Loopback(base, path string) (string, error) {
	u, err := url.Parse(base)
	if err != nil || u.Scheme != "http" || u.User != nil || u.Fragment != "" || u.RawQuery != "" || u.ForceQuery || u.Path != "" && u.Path != "/" {
		return "", errors.New("oauth: expected a loopback HTTP origin")
	}
	switch u.Hostname() {
	case "127.0.0.1", "localhost", "::1":
	default:
		return "", errors.New("oauth: expected a loopback host")
	}
	port, err := strconv.ParseUint(u.Port(), 10, 16)
	if err != nil || port == 0 {
		return "", errors.New("oauth: missing or invalid callback port")
	}
	u.Path = path
	return u.String(), nil
}

// Authorize verifies the redirect and single-use state before returning
// the decoded code. Never include the full callback in an error.
func Authorize(ctx context.Context, in auth.Interaction, cfg oauth2.Config, verifier string, extra ...oauth2.AuthCodeOption) (string, error) {
	if err := ctx.Err(); err != nil {
		return "", err
	}
	if in.Authorize == nil {
		return "", errors.New("oauth: missing authorization callback")
	}
	state := oauth2.GenerateVerifier()
	raw, err := in.Authorize(ctx, cfg.AuthCodeURL(state, append(extra, oauth2.S256ChallengeOption(verifier))...))
	if err != nil {
		return "", err
	}
	if err := ctx.Err(); err != nil {
		return "", err
	}
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || u.User != nil || u.Fragment != "" || u.Scheme+"://"+u.Host+u.EscapedPath() != cfg.RedirectURL {
		return "", errors.New("oauth: unexpected callback")
	}
	q, err := url.ParseQuery(u.RawQuery)
	if err != nil || q.Has("error") || len(q["state"]) != 1 || q.Get("state") != state || len(q["code"]) != 1 || q.Get("code") == "" {
		return "", errors.New("oauth: invalid authorization response")
	}
	return q.Get("code"), nil
}
