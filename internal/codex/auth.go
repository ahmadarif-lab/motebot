// Package codex talks to OpenAI's Codex backend with a ChatGPT subscription.
package codex

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"time"
)

const (
	clientID    = "app_EMoamEEZ73f0CkXaXp7hrann"
	authorize   = "https://auth.openai.com/oauth/authorize"
	tokenURL    = "https://auth.openai.com/oauth/token"
	redirectURI = "http://localhost:1455/auth/callback"
)

type tokens struct {
	Access  string    `json:"access_token"`
	Refresh string    `json:"refresh_token"`
	Account string    `json:"account_id"`
	Expires time.Time `json:"expires_at"`
}

// Auth keeps this bot's own sign-in in a file only it can read.
type Auth struct {
	path     string
	TokenURL string
	http     *http.Client

	mu  sync.Mutex
	now tokens
}

func NewAuth(path string) *Auth {
	return &Auth{path: path, TokenURL: tokenURL, http: &http.Client{Timeout: 30 * time.Second}}
}

// SignedIn reports whether a sign-in has been stored.
func (a *Auth) SignedIn() bool {
	_, err := os.Stat(a.path)
	return err == nil
}

// Token returns a valid access token, renewing it when it is about to expire or
// when force is set (the backend refused it).
func (a *Auth) Token(ctx context.Context, force bool) (access, account string, err error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if a.now.Access == "" {
		raw, err := os.ReadFile(a.path)
		if err != nil {
			return "", "", fmt.Errorf("not signed in, run the login command: %w", err)
		}
		if err := json.Unmarshal(raw, &a.now); err != nil {
			return "", "", err
		}
	}
	if force || time.Until(a.now.Expires) < 5*time.Minute {
		next, err := a.request(ctx, url.Values{"grant_type": {"refresh_token"}, "refresh_token": {a.now.Refresh}, "client_id": {clientID}})
		if err != nil {
			return "", "", fmt.Errorf("renewing the sign-in: %w", err)
		}
		if next.Refresh == "" {
			next.Refresh = a.now.Refresh
		}
		if next.Account == "" {
			next.Account = a.now.Account
		}
		a.now = next
		if err := a.save(); err != nil {
			return "", "", err
		}
	}
	return a.now.Access, a.now.Account, nil
}

func (a *Auth) request(ctx context.Context, form url.Values) (tokens, error) {
	var out tokens
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.TokenURL, strings.NewReader(form.Encode()))
	if err != nil {
		return out, err
	}
	req.Header.Set("content-type", "application/x-www-form-urlencoded")
	res, err := a.http.Do(req)
	if err != nil {
		return out, err
	}
	defer res.Body.Close()
	var reply struct {
		Access  string `json:"access_token"`
		Refresh string `json:"refresh_token"`
		ID      string `json:"id_token"`
		Expires int    `json:"expires_in"`
	}
	if res.StatusCode != http.StatusOK {
		return out, fmt.Errorf("sign-in server answered %d", res.StatusCode)
	}
	if err := json.NewDecoder(io.LimitReader(res.Body, 1<<20)).Decode(&reply); err != nil || reply.Access == "" {
		return out, errors.New("sign-in server sent no token")
	}
	out = tokens{Access: reply.Access, Refresh: reply.Refresh, Expires: time.Now().Add(time.Duration(reply.Expires) * time.Second)}
	if reply.Expires == 0 {
		out.Expires = time.Now().Add(time.Hour)
	}
	if out.Account = account(reply.Access); out.Account == "" {
		out.Account = account(reply.ID)
	}
	return out, nil
}

func (a *Auth) save() error {
	raw, err := json.Marshal(a.now)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(a.path), 0o700); err != nil {
		return err
	}
	tmp := a.path + ".tmp"
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, a.path)
}

// account reads the ChatGPT account id from a token.
func account(jwt string) string {
	parts := strings.Split(jwt, ".")
	if len(parts) < 2 {
		return ""
	}
	raw, err := base64.RawURLEncoding.DecodeString(strings.TrimRight(parts[1], "="))
	if err != nil {
		return ""
	}
	var claims struct {
		Auth struct {
			Account string `json:"chatgpt_account_id"`
		} `json:"https://api.openai.com/auth"`
	}
	json.Unmarshal(raw, &claims)
	return claims.Auth.Account
}

func random() string {
	b := make([]byte, 32)
	rand.Read(b)
	return base64.RawURLEncoding.EncodeToString(b)
}

// Login runs the browser sign-in. On a server, forward port 1455 over SSH first.
func (a *Auth) Login(ctx context.Context, out io.Writer) error {
	verifier, state := random(), random()
	challenge := sha256.Sum256([]byte(verifier))
	query := url.Values{
		"response_type": {"code"}, "client_id": {clientID}, "redirect_uri": {redirectURI},
		"scope": {"openid profile email offline_access"}, "state": {state},
		"code_challenge": {base64.RawURLEncoding.EncodeToString(challenge[:])}, "code_challenge_method": {"S256"},
		"codex_cli_simplified_flow": {"true"}, "id_token_add_organizations": {"true"},
	}
	listener, err := net.Listen("tcp", "127.0.0.1:1455")
	if err != nil {
		return err
	}
	codes := make(chan string, 1)
	server := &http.Server{ReadHeaderTimeout: 10 * time.Second, Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/auth/callback" || r.URL.Query().Get("state") != state || r.URL.Query().Get("code") == "" {
			http.Error(w, "not a sign-in reply", http.StatusBadRequest)
			return
		}
		io.WriteString(w, "Signed in. You can close this tab.")
		select {
		case codes <- r.URL.Query().Get("code"):
		default:
		}
	})}
	go server.Serve(listener)
	defer server.Close()
	fmt.Fprintf(out, "Open this URL and approve:\n%s?%s\n", authorize, query.Encode())

	select {
	case <-ctx.Done():
		return ctx.Err()
	case <-time.After(15 * time.Minute):
		return errors.New("sign-in timed out")
	case code := <-codes:
		t, err := a.request(ctx, url.Values{"grant_type": {"authorization_code"}, "code": {code}, "client_id": {clientID}, "redirect_uri": {redirectURI}, "code_verifier": {verifier}})
		if err != nil {
			return err
		}
		a.mu.Lock()
		defer a.mu.Unlock()
		a.now = t
		if err := a.save(); err != nil {
			return err
		}
		time.Sleep(500 * time.Millisecond) // let the reply reach the browser
		fmt.Fprintln(out, "Signed in.")
		return nil
	}
}
