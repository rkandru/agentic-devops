package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"strings"
	"time"
)

// agentGetter reads one kagent Agent. The Job's ServiceAccount may only get,
// list and watch Agents (charts/agent-catalog/templates/agent-smoke.yaml).
type agentGetter interface {
	GetAgent(ctx context.Context, namespace, name string) (*agentObject, error)
}

var errNotFound = errors.New("not found")

type condition struct {
	Type               string `json:"type"`
	Status             string `json:"status"`
	Reason             string `json:"reason"`
	Message            string `json:"message"`
	ObservedGeneration int64  `json:"observedGeneration"`
}

type agentObject struct {
	Metadata struct {
		Generation int64 `json:"generation"`
	} `json:"metadata"`
	Status struct {
		ObservedGeneration       int64       `json:"observedGeneration"`
		Conditions               []condition `json:"conditions"`
		DesiredRevision          string      `json:"desiredRevision"`
		LatestSuccessfulRevision string      `json:"latestSuccessfulRevision"`
	} `json:"status"`
}

// agentState is what one read of the Agent says.
type agentState struct {
	found bool
	obj   *agentObject
}

// ready reports whether the Agent is Ready for its current spec: a Ready
// condition from the current generation, and the revision kagent wants (which
// also follows the prompt ConfigMap) already built.
func (s agentState) ready() bool {
	if !s.found {
		return false
	}
	a := s.obj
	gen := a.Metadata.Generation
	if a.Status.ObservedGeneration < gen {
		return false
	}
	if a.Status.DesiredRevision != "" && a.Status.DesiredRevision != a.Status.LatestSuccessfulRevision {
		return false
	}
	for _, c := range a.Status.Conditions {
		if c.Type == "Ready" {
			return c.Status == "True" && c.ObservedGeneration >= gen
		}
	}
	return false
}

// describe names why the Agent is not Ready: every condition that is not True,
// most specific first (Ready is usually just "blocked by ResolvedRefs").
func (s agentState) describe() string {
	if !s.found {
		return "the Agent does not exist"
	}
	a := s.obj
	var parts []string
	for _, c := range a.Status.Conditions {
		if c.Status != "True" && c.Type != "Ready" {
			parts = append(parts, fmt.Sprintf("%s=%s (%s): %s", c.Type, c.Status, c.Reason, c.Message))
		}
	}
	for _, c := range a.Status.Conditions {
		if c.Type == "Ready" {
			if c.Status != "True" {
				parts = append(parts, fmt.Sprintf("Ready=%s (%s): %s", c.Status, c.Reason, c.Message))
			} else if c.ObservedGeneration < a.Metadata.Generation {
				parts = append(parts, fmt.Sprintf("Ready is from generation %d; the Agent is at generation %d", c.ObservedGeneration, a.Metadata.Generation))
			}
		}
	}
	if a.Status.ObservedGeneration < a.Metadata.Generation {
		parts = append(parts, fmt.Sprintf("kagent has not observed generation %d yet", a.Metadata.Generation))
	}
	if a.Status.DesiredRevision != "" && a.Status.DesiredRevision != a.Status.LatestSuccessfulRevision {
		parts = append(parts, "kagent is still building the new revision")
	}
	if len(parts) == 0 {
		if len(a.Status.Conditions) == 0 {
			return "kagent has not reported any status"
		}
		return "Ready"
	}
	return strings.Join(parts, "; ")
}

// waitReady polls the Agent until it has been Ready on two reads in a row (a
// prompt-only change moves desiredRevision a moment after the sync), or until
// timeout. The returned state is the last one read.
func waitReady(ctx context.Context, kube agentGetter, namespace, name string, timeout, poll time.Duration) (agentState, error) {
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	var st agentState
	var lastErr error
	streak := 0
	for {
		obj, err := kube.GetAgent(ctx, namespace, name)
		switch {
		case err == nil:
			st, lastErr = agentState{found: true, obj: obj}, nil
		case errors.Is(err, errNotFound):
			st, lastErr = agentState{}, nil
		case ctx.Err() == nil:
			lastErr = err
		}
		if st.ready() && lastErr == nil {
			streak++
			if streak >= 2 {
				return st, nil
			}
		} else {
			streak = 0
		}
		select {
		case <-ctx.Done():
			if lastErr != nil {
				return st, fmt.Errorf("could not read the Agent: %w", lastErr)
			}
			return st, errors.New(st.describe())
		case <-time.After(poll):
		}
	}
}

// kubeClient is a minimal in-cluster client for one GET.
type kubeClient struct {
	base      string
	tokenFile string
	http      *http.Client
}

func newKubeClient(base, tokenFile, caFile string) (*kubeClient, error) {
	tr := http.DefaultTransport.(*http.Transport).Clone()
	if pem, err := os.ReadFile(caFile); err == nil {
		pool := x509.NewCertPool()
		if !pool.AppendCertsFromPEM(pem) {
			return nil, fmt.Errorf("no certificates in %s", caFile)
		}
		tr.TLSClientConfig = &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12}
	}
	return &kubeClient{base: strings.TrimRight(base, "/"), tokenFile: tokenFile, http: &http.Client{Transport: tr, Timeout: 15 * time.Second}}, nil
}

func (k *kubeClient) GetAgent(ctx context.Context, namespace, name string) (*agentObject, error) {
	req, err := http.NewRequestWithContext(ctx, http.MethodGet,
		fmt.Sprintf("%s/apis/api.kagent.dev/v1alpha3/namespaces/%s/agents/%s", k.base, namespace, name), nil)
	if err != nil {
		return nil, err
	}
	// The projected token rotates, so it is read on every call.
	if tok, err := os.ReadFile(k.tokenFile); err == nil {
		req.Header.Set("Authorization", "Bearer "+strings.TrimSpace(string(tok)))
	}
	req.Header.Set("Accept", "application/json")
	resp, err := k.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<20))
	switch resp.StatusCode {
	case http.StatusOK:
	case http.StatusNotFound:
		return nil, errNotFound
	default:
		return nil, fmt.Errorf("GET agent %s/%s: %s: %s", namespace, name, resp.Status, strings.TrimSpace(string(body)))
	}
	var a agentObject
	if err := json.Unmarshal(body, &a); err != nil {
		return nil, fmt.Errorf("decode agent: %w", err)
	}
	return &a, nil
}
