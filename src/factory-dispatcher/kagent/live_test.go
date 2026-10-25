package kagent

import (
	"context"
	"fmt"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/rkandru/agentic-devops/src/factory-dispatcher/dispatcher"
)

// TestLive drives a real kagent. It runs only with KAGENT_LIVE_ADDR set, e.g.
//
//	kubectl -n kagent port-forward svc/kagent-controller 18083:8083 &
//	KAGENT_LIVE_ADDR=localhost:18083 KAGENT_LIVE_AGENT=snapshot-check go test ./kagent -run Live -v
//
// KAGENT_LIVE_PUSH_TOKEN and KAGENT_LIVE_PUSH_AUDIENCE, from a callback
// captured in the cluster, check the verifier against the real JWKS.
func TestLive(t *testing.T) {
	addr, agent := os.Getenv("KAGENT_LIVE_ADDR"), os.Getenv("KAGENT_LIVE_AGENT")
	if addr == "" || agent == "" {
		t.Skip("KAGENT_LIVE_ADDR and KAGENT_LIVE_AGENT not set")
	}
	r, err := New(Config{Addr: addr, Namespace: "kagent", CallbackBase: "http://recv.factory.svc.cluster.local:8080",
		Issuer:  "http://kagent-controller.kagent.svc.cluster.local:8083",
		JWKSURL: "http://" + addr + "/.well-known/jwks.json"})
	if err != nil {
		t.Fatal(err)
	}
	defer r.Close()
	ctx, cancel := context.WithTimeout(context.Background(), 4*time.Minute)
	defer cancel()

	runID := fmt.Sprintf("live-%d", time.Now().UnixNano())
	id, err := r.StartSession(ctx, agent, runID, "live test "+runID, "ping")
	if err != nil {
		t.Fatal(err)
	}
	if again, err := r.StartSession(ctx, agent, runID, "live test "+runID, "ping"); err != nil || again != id {
		t.Fatalf("repeat StartSession = %q, %v", again, err)
	}
	wait := func(want dispatcher.TurnState) dispatcher.TurnStatus {
		for {
			s, err := r.TurnStatus(ctx, id)
			if err != nil {
				t.Fatal(err)
			}
			t.Logf("turn status: %+v", s)
			if s.State == want {
				return s
			}
			select {
			case <-ctx.Done():
				t.Fatal("timed out")
			case <-time.After(2 * time.Second):
			}
		}
	}
	wait(dispatcher.TurnEnded)
	if err := r.SendTurn(ctx, id, "ping again"); err != nil {
		t.Fatal(err)
	}
	wait(dispatcher.TurnEnded)
	out, err := r.Transcript(ctx, id)
	if err != nil {
		t.Fatal(err)
	}
	t.Logf("transcript:\n%s", out)
	if !strings.Contains(string(out), "Turn 2") {
		t.Error("transcript lacks the second Turn")
	}
	if err := r.CancelSession(ctx, id); err != nil {
		t.Errorf("CancelSession of a finished Turn: %v", err)
	}

	if tok, aud := os.Getenv("KAGENT_LIVE_PUSH_TOKEN"), os.Getenv("KAGENT_LIVE_PUSH_AUDIENCE"); tok != "" {
		c, err := r.verifier.verify(tok, aud)
		if err != nil {
			t.Errorf("a real callback token did not verify: %v", err)
		}
		t.Logf("verified real callback token: task %s", c.TaskID)
	}
}
