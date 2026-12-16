package builder

import (
	"bytes"
	"context"
	"crypto"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/json"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"io/fs"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"
)

// GitHubDispatcher dispatches the Agent PR Workflow as the builder's GitHub
// App. The App's credential is read from CredentialDir (files appId and
// privateKey, an optional Secret mount) on every call, so the server starts
// without it and picks it up once the Secret exists. Each installation token
// is minted for this one repository with only actions: write, whatever else
// the App was granted, and used for one dispatch.
type GitHubDispatcher struct {
	API           string // https://api.github.com
	Repo          string // owner/name
	Workflow      string // agent-pr.yaml
	Ref           string // the branch the workflow file is dispatched from
	CredentialDir string
	HTTP          *http.Client
	Now           func() time.Time
}

// Dispatch implements Dispatcher.
func (g *GitHubDispatcher) Dispatch(ctx context.Context, inputs map[string]string) error {
	appID, key, err := g.credential()
	if err != nil {
		return err
	}
	token, err := g.installationToken(ctx, appID, key)
	if err != nil {
		return err
	}
	body := map[string]any{"ref": g.Ref, "inputs": inputs}
	path := fmt.Sprintf("/repos/%s/actions/workflows/%s/dispatches", g.Repo, g.Workflow)
	if err := g.send(ctx, "token "+token, http.MethodPost, path, body, nil); err != nil {
		return fmt.Errorf("dispatch the Agent PR Workflow: %w", err)
	}
	return nil
}

func (g *GitHubDispatcher) credential() (int64, *rsa.PrivateKey, error) {
	idBytes, err1 := os.ReadFile(filepath.Join(g.CredentialDir, "appId"))
	keyBytes, err2 := os.ReadFile(filepath.Join(g.CredentialDir, "privateKey"))
	if errors.Is(err1, fs.ErrNotExist) || errors.Is(err2, fs.ErrNotExist) {
		return 0, nil, ErrNoCredential
	}
	if err := errors.Join(err1, err2); err != nil {
		return 0, nil, fmt.Errorf("read the builder's GitHub credential: %w", err)
	}
	appID, err := strconv.ParseInt(strings.TrimSpace(string(idBytes)), 10, 64)
	if err != nil {
		return 0, nil, errors.New("the builder's GitHub credential is broken: appId is not a number (rerun scripts/agent-builder-app-wizard.sh)")
	}
	key, err := parsePrivateKey(keyBytes)
	if err != nil {
		return 0, nil, fmt.Errorf("the builder's GitHub credential is broken (rerun scripts/agent-builder-app-wizard.sh): %w", err)
	}
	return appID, key, nil
}

func (g *GitHubDispatcher) installationToken(ctx context.Context, appID int64, key *rsa.PrivateKey) (string, error) {
	jwt, err := appJWT(appID, key, g.now())
	if err != nil {
		return "", err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := g.send(ctx, "Bearer "+jwt, http.MethodGet, "/repos/"+g.Repo+"/installation", nil, &inst); err != nil {
		return "", fmt.Errorf("find the builder App's installation on %s: %w", g.Repo, err)
	}
	_, name, _ := strings.Cut(g.Repo, "/")
	req := map[string]any{"repositories": []string{name}, "permissions": map[string]string{"actions": "write"}}
	var minted struct {
		Token string `json:"token"`
	}
	if err := g.send(ctx, "Bearer "+jwt, http.MethodPost, fmt.Sprintf("/app/installations/%d/access_tokens", inst.ID), req, &minted); err != nil {
		return "", fmt.Errorf("mint an actions:write token for %s: %w", g.Repo, err)
	}
	return minted.Token, nil
}

func (g *GitHubDispatcher) now() time.Time {
	if g.Now != nil {
		return g.Now()
	}
	return time.Now()
}

func (g *GitHubDispatcher) send(ctx context.Context, auth, method, path string, body, into any) error {
	var rd io.Reader
	if body != nil {
		b, err := json.Marshal(body)
		if err != nil {
			return err
		}
		rd = bytes.NewReader(b)
	}
	req, err := http.NewRequestWithContext(ctx, method, strings.TrimSuffix(g.API, "/")+path, rd)
	if err != nil {
		return err
	}
	req.Header.Set("Authorization", auth)
	req.Header.Set("Accept", "application/vnd.github+json")
	req.Header.Set("X-GitHub-Api-Version", "2022-11-28")
	if body != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	client := g.HTTP
	if client == nil {
		client = http.DefaultClient
	}
	resp, err := client.Do(req)
	if err != nil {
		return err
	}
	defer resp.Body.Close()
	data, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	if resp.StatusCode/100 != 2 {
		msg := string(data)
		if len(msg) > 300 {
			msg = msg[:300]
		}
		return fmt.Errorf("github %s %s: %d %s", method, path, resp.StatusCode, msg)
	}
	if into != nil {
		return json.Unmarshal(data, into)
	}
	return nil
}

// appJWT is a short-lived RS256 token that authenticates as the App itself.
func appJWT(appID int64, key *rsa.PrivateKey, now time.Time) (string, error) {
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		"iat": now.Add(-time.Minute).Unix(), // backdated for clock drift
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": strconv.FormatInt(appID, 10),
	})
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

func parsePrivateKey(pemKey []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return nil, errors.New("the private key is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse the private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the private key is not RSA")
	}
	return key, nil
}
