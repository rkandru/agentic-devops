package kagent

import (
	"crypto/ed25519"
	"encoding/base64"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"strings"
	"sync"
	"time"
)

const (
	pushPath        = "/push/"
	maxPushBody     = 1 << 20
	clockSkew       = 30 * time.Second
	jwksRefetchWait = 30 * time.Second
)

// pushVerifier checks the JWT kagent signs on every push callback: EdDSA, by
// the controller's key from its JWKS, issued by the controller, for exactly
// the URL the Dispatcher registered.
type pushVerifier struct {
	issuer, jwksURL string
	http            *http.Client
	now             func() time.Time

	mu      sync.Mutex
	keys    map[string]ed25519.PublicKey
	fetched time.Time
}

type jwtClaims struct {
	Issuer    string          `json:"iss"`
	Audience  json.RawMessage `json:"aud"`
	Expires   int64           `json:"exp"`
	NotBefore int64           `json:"nbf"`
	TaskID    string          `json:"taskId"`
}

func (c jwtClaims) audiences() []string {
	var many []string
	if json.Unmarshal(c.Audience, &many) == nil {
		return many
	}
	var one string
	if json.Unmarshal(c.Audience, &one) == nil {
		return []string{one}
	}
	return nil
}

// verify checks token and returns its claims; wantAudience is the callback URL.
func (v *pushVerifier) verify(token, wantAudience string) (jwtClaims, error) {
	parts := strings.Split(token, ".")
	if len(parts) != 3 {
		return jwtClaims{}, errors.New("not a JWT")
	}
	enc := base64.RawURLEncoding
	headerJSON, err := enc.DecodeString(parts[0])
	if err != nil {
		return jwtClaims{}, errors.New("bad JWT header")
	}
	var header struct {
		Alg string `json:"alg"`
		Kid string `json:"kid"`
	}
	if err := json.Unmarshal(headerJSON, &header); err != nil || header.Alg != "EdDSA" {
		return jwtClaims{}, fmt.Errorf("unsupported JWT algorithm %q", header.Alg)
	}
	sig, err := enc.DecodeString(parts[2])
	if err != nil {
		return jwtClaims{}, errors.New("bad JWT signature")
	}
	key, err := v.key(header.Kid)
	if err != nil {
		return jwtClaims{}, err
	}
	if !ed25519.Verify(key, []byte(parts[0]+"."+parts[1]), sig) {
		return jwtClaims{}, errors.New("JWT signature does not verify")
	}
	claimsJSON, err := enc.DecodeString(parts[1])
	if err != nil {
		return jwtClaims{}, errors.New("bad JWT claims")
	}
	var c jwtClaims
	if err := json.Unmarshal(claimsJSON, &c); err != nil {
		return jwtClaims{}, errors.New("bad JWT claims")
	}
	now := v.now()
	switch {
	case c.Issuer != v.issuer:
		return c, fmt.Errorf("JWT issuer %q is not %q", c.Issuer, v.issuer)
	case !contains(c.audiences(), wantAudience):
		return c, fmt.Errorf("JWT audience %v does not include %s", c.audiences(), wantAudience)
	case c.Expires == 0 || now.After(time.Unix(c.Expires, 0).Add(clockSkew)):
		return c, errors.New("JWT has expired")
	case c.NotBefore != 0 && now.Add(clockSkew).Before(time.Unix(c.NotBefore, 0)):
		return c, errors.New("JWT is not valid yet")
	}
	return c, nil
}

func contains(list []string, s string) bool {
	for _, x := range list {
		if x == s {
			return true
		}
	}
	return false
}

// key returns the public key for kid, refetching the JWKS once when the kid is
// unknown (a rotated key), but not more often than jwksRefetchWait.
func (v *pushVerifier) key(kid string) (ed25519.PublicKey, error) {
	v.mu.Lock()
	defer v.mu.Unlock()
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	if v.keys != nil && v.now().Sub(v.fetched) < jwksRefetchWait {
		return nil, fmt.Errorf("unknown JWT key %q", kid)
	}
	resp, err := v.http.Get(v.jwksURL)
	if err != nil {
		return nil, fmt.Errorf("fetch JWKS: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return nil, fmt.Errorf("fetch JWKS: %s", resp.Status)
	}
	var set struct {
		Keys []struct {
			Kty, Crv, Kid, X string
		} `json:"keys"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxPushBody)).Decode(&set); err != nil {
		return nil, fmt.Errorf("decode JWKS: %w", err)
	}
	v.fetched = v.now()
	v.keys = map[string]ed25519.PublicKey{}
	for _, k := range set.Keys {
		if k.Kty != "OKP" || k.Crv != "Ed25519" {
			continue
		}
		x, err := base64.RawURLEncoding.DecodeString(k.X)
		if err != nil || len(x) != ed25519.PublicKeySize {
			continue
		}
		v.keys[k.Kid] = ed25519.PublicKey(x)
	}
	if k, ok := v.keys[kid]; ok {
		return k, nil
	}
	return nil, fmt.Errorf("unknown JWT key %q", kid)
}

// Handler serves the callbacks kagent posts when a Turn's task changes state.
// A callback that fails verification is refused and ignored. A verified one
// whose task has stopped (completed, failed, cancelled, rejected, or waiting
// on input) wakes the Dispatcher; the sweep then reads the real state by
// polling, so a lost callback only delays a Run.
func (r *Runtime) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.HandleFunc("POST "+pushPath+"{session}", func(w http.ResponseWriter, req *http.Request) {
		sessionID := req.PathValue("session")
		token, ok := strings.CutPrefix(req.Header.Get("Authorization"), "Bearer ")
		if !ok {
			http.Error(w, "missing bearer token", http.StatusUnauthorized)
			return
		}
		if _, err := r.verifier.verify(token, r.callbackURL(sessionID)); err != nil {
			log.Printf("push callback for session %s refused: %v", sessionID, err)
			http.Error(w, "unauthorized", http.StatusUnauthorized)
			return
		}
		var event struct {
			StatusUpdate *struct {
				Status struct{ State string } `json:"status"`
			} `json:"statusUpdate"`
			Task *struct {
				Status struct{ State string } `json:"status"`
			} `json:"task"`
		}
		if err := json.NewDecoder(io.LimitReader(req.Body, maxPushBody)).Decode(&event); err != nil {
			http.Error(w, "bad body", http.StatusBadRequest)
			return
		}
		state := ""
		switch {
		case event.StatusUpdate != nil:
			state = event.StatusUpdate.Status.State
		case event.Task != nil:
			state = event.Task.Status.State
		}
		log.Printf("push callback for session %s: %s", sessionID, state)
		if stopped(state) && r.wake != nil {
			r.wake()
		}
		w.WriteHeader(http.StatusOK)
	})
	return mux
}

func stopped(state string) bool {
	switch state {
	case "TASK_STATE_COMPLETED", "TASK_STATE_FAILED", "TASK_STATE_CANCELED", "TASK_STATE_REJECTED",
		"TASK_STATE_INPUT_REQUIRED", "TASK_STATE_AUTH_REQUIRED":
		return true
	}
	return false
}
