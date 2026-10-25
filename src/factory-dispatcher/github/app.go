// Package github is the production Forge: the Dispatcher's GitHub App talking
// to the REST API (and GraphQL, for the one thing REST cannot do) and to git.
package github

import (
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
	"strconv"
	"sync"
	"time"
)

// tokenMargin is how long before an installation token expires it is renewed.
const tokenMargin = 5 * time.Minute

// appAuth signs as the GitHub App and trades that for installation tokens,
// one per repository, since the App is installed on specific repos only.
type appAuth struct {
	appID int64
	key   *rsa.PrivateKey
	now   func() time.Time

	mu     sync.Mutex
	tokens map[string]installationToken
}

type installationToken struct {
	value   string
	expires time.Time
}

func newAppAuth(appID int64, pemKey []byte, now func() time.Time) (*appAuth, error) {
	key, err := parsePrivateKey(pemKey)
	if err != nil {
		return nil, err
	}
	return &appAuth{appID: appID, key: key, now: now, tokens: map[string]installationToken{}}, nil
}

func parsePrivateKey(pemKey []byte) (*rsa.PrivateKey, error) {
	block, _ := pem.Decode(pemKey)
	if block == nil {
		return nil, errors.New("the GitHub App private key is not PEM")
	}
	if key, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return key, nil
	}
	parsed, err := x509.ParsePKCS8PrivateKey(block.Bytes)
	if err != nil {
		return nil, fmt.Errorf("parse the GitHub App private key: %w", err)
	}
	key, ok := parsed.(*rsa.PrivateKey)
	if !ok {
		return nil, errors.New("the GitHub App private key is not RSA")
	}
	return key, nil
}

// jwt returns a short-lived RS256 token that authenticates as the App itself.
func (a *appAuth) jwt() (string, error) {
	now := a.now()
	header, _ := json.Marshal(map[string]string{"alg": "RS256", "typ": "JWT"})
	claims, _ := json.Marshal(map[string]any{
		// iat is backdated a minute for clock drift; GitHub allows 10 minutes in all.
		"iat": now.Add(-time.Minute).Unix(),
		"exp": now.Add(9 * time.Minute).Unix(),
		"iss": strconv.FormatInt(a.appID, 10),
	})
	enc := base64.RawURLEncoding
	signing := enc.EncodeToString(header) + "." + enc.EncodeToString(claims)
	sum := sha256.Sum256([]byte(signing))
	sig, err := rsa.SignPKCS1v15(rand.Reader, a.key, crypto.SHA256, sum[:])
	if err != nil {
		return "", err
	}
	return signing + "." + enc.EncodeToString(sig), nil
}

// token returns an installation token for repo, renewing it when it is near
// its expiry.
func (a *appAuth) token(ctx context.Context, c *client, repo string) (string, error) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if t, ok := a.tokens[repo]; ok && a.now().Add(tokenMargin).Before(t.expires) {
		return t.value, nil
	}
	appJWT, err := a.jwt()
	if err != nil {
		return "", err
	}
	var inst struct {
		ID int64 `json:"id"`
	}
	if err := c.send(ctx, appJWT, "GET", "/repos/"+repo+"/installation", nil, &inst); err != nil {
		return "", fmt.Errorf("find the App's installation on %s: %w", repo, err)
	}
	var minted struct {
		Token     string    `json:"token"`
		ExpiresAt time.Time `json:"expires_at"`
	}
	if err := c.send(ctx, appJWT, "POST", fmt.Sprintf("/app/installations/%d/access_tokens", inst.ID), nil, &minted); err != nil {
		return "", fmt.Errorf("mint an installation token for %s: %w", repo, err)
	}
	a.tokens[repo] = installationToken{value: minted.Token, expires: minted.ExpiresAt}
	return minted.Token, nil
}
