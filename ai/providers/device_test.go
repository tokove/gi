package providers_test

import (
	"context"
	"errors"
	"io"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/tokove/gi/ai/auth"
	"github.com/tokove/gi/ai/providers/meta"
	"github.com/tokove/gi/ai/providers/xai"
)

func oauthResponse(status int, body string) *http.Response {
	return &http.Response{
		StatusCode: status,
		Header:     http.Header{"Content-Type": {"application/json"}},
		Body:       io.NopCloser(strings.NewReader(body)),
	}
}

func TestDeviceLogin(t *testing.T) {
	for _, name := range []string{"xai", "meta"} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()
			deviceAuthURL, tokenURL := "https://auth.x.ai/oauth2/device/code", "https://auth.x.ai/oauth2/token"
			if name == "meta" {
				deviceAuthURL = "https://auth.meta.com/oidc/device/authorization/"
				tokenURL = "https://auth.meta.com/oidc/device/token/"
			}
			notified := false
			mintCalls := 0
			client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
				defer r.Body.Close()
				if r.Method != "POST" {
					t.Error("unexpected method")
				}
				if r.URL.String() == "https://api.meta.ai/muse-code/key" {
					if name != "meta" || r.Header.Get("Authorization") != "Bearer identity" || r.Header.Get("X-Api-Version") != "1.0.0" {
						t.Error("wrong mint request")
					}
					mintCalls++
					if mintCalls == 1 {
						return oauthResponse(200, `{"api_key":"first"}`), nil
					}
					return oauthResponse(200, `{"api_key":"second"}`), nil
				}
				if err := r.ParseForm(); err != nil {
					return nil, err
				}
				if r.PostForm.Get("client_id") != "host" {
					t.Error("missing host client ID")
				}
				switch r.URL.String() {
				case deviceAuthURL:
					return oauthResponse(200, `{"device_code":"private","user_code":"ABC","interval":1,`+
						`"expires_in":30,"verification_uri":"https://example.org","verification_uri_complete":"https://example.org/verify"}`), nil
				case tokenURL:
					if !notified {
						t.Error("polled before notifying host")
					}
					if r.PostForm.Get("grant_type") == "refresh_token" {
						if r.PostForm.Get("refresh_token") != "refresh" {
							t.Error("missing refresh token")
						}
						return oauthResponse(200, `{"access_token":"second","expires_in":3600}`), nil
					}
					if r.PostForm.Get("device_code") != "private" {
						t.Error("missing device code")
					}
					if name == "meta" {
						return oauthResponse(200, `{"access_token":"identity"}`), nil
					}
					return oauthResponse(200, `{"access_token":"first","refresh_token":"refresh","expires_in":3600}`), nil
				}
				return nil, errors.New("unexpected endpoint")
			})}
			provider := xai.OAuth("host", client)
			if name == "meta" {
				provider = meta.OAuth("host", client)
			}
			ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
			defer cancel()
			c, err := provider.LoginDevice(ctx, func(_ context.Context, info auth.DeviceCode) error {
				if info.UserCode != "ABC" || info.VerificationURI != "https://example.org/verify" {
					t.Error("incorrect notification")
				}
				notified = true
				return nil
			})
			if err != nil || c.Access != "first" || c.Refresh == "" || !c.Expires.After(time.Now()) {
				t.Fatal("login failed", err)
			}
			next, err := provider.Refresh(ctx, c)
			if err != nil || next.Access != "second" || next.Refresh != c.Refresh {
				t.Fatal("refresh failed", err)
			}
		})
	}
}

func TestDeviceLoginRejectsUnsafeResponse(t *testing.T) {
	for _, status := range []int{200, 403} {
		client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
			defer r.Body.Close()
			return oauthResponse(status, `{"device_code":"secret","user_code":"ABC","verification_uri":"http://example.org"}`), nil
		})}
		_, err := xai.OAuth("host", client).LoginDevice(context.Background(), func(context.Context, auth.DeviceCode) error {
			t.Error("unexpected host notification")
			return nil
		})
		if err == nil || strings.Contains(err.Error(), "secret") {
			t.Fatal("unexpected authorization or disclosed response")
		}
	}
}

func TestDeviceLoginCancel(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	client := &http.Client{Transport: transport(func(r *http.Request) (*http.Response, error) {
		defer r.Body.Close()
		if r.URL.Path != "/oauth2/device/code" {
			t.Error("unexpected polling")
		}
		return oauthResponse(200, `{"device_code":"secret","user_code":"ABC","verification_uri":"https://example.org"}`), nil
	})}
	_, err := xai.OAuth("host", client).LoginDevice(ctx, func(context.Context, auth.DeviceCode) error {
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}
