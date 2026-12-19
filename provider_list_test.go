// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"encoding/json"
	"strings"
	"testing"
	"time"
)

func listPick(t *testing.T, e *engine, providers []string, c []candidate) discoveryDecision {
	t.Helper()
	body := invoke(e, "scheduler.pick", map[string]any{
		"Provider": "", "Providers": providers, "Candidates": c, "Model": "private-model",
		"Options": map[string]any{"Metadata": map[string]string{
			"canonical_session_id": "private-session", "selection_id": "private-selection",
		}, "Headers": map[string][]string{"Authorization": {"private-header"}}},
	})
	var envelope struct {
		OK     bool
		Result discoveryDecision
	}
	if err := json.Unmarshal(body, &envelope); err != nil || !envelope.OK {
		t.Fatal("bad pick response")
	}
	return envelope.Result
}

func TestProviderListWeekly(t *testing.T) {
	e, _ := fixture()
	meteredSample(t, e, "early", "private-model", "premium", 33, 24*time.Hour)
	meteredSample(t, e, "late", "private-model", "premium", 4, 96*time.Hour)
	c := request("codex", "late", "early").Candidates
	if got := listPick(t, e, []string{"codex"}, c); !got.Handled || got.Reject || got.AuthID != "early" {
		t.Fatalf("single provider list must rank the earlier weekly reset: %+v", got)
	}
	c[1].Status = "disabled"
	if got := listPick(t, e, []string{"codex"}, c); got.AuthID != "late" {
		t.Fatalf("disabled candidate was not filtered: %+v", got)
	}
	seed(e, "claude", "late", 2*time.Hour)
	seed(e, "claude", "early", 4*time.Hour)
	if got := listPick(t, e, []string{"claude"}, request("claude", "early", "late").Candidates); got.AuthID != "late" {
		t.Fatalf("Claude must use its own weekly windows: %+v", got)
	}
}

func TestProviderListAmbiguity(t *testing.T) {
	e, _ := fixture()
	seed(e, "codex", "one", time.Hour)
	seed(e, "claude", "two", 2*time.Hour)
	c := request("codex", "one").Candidates
	mixed := append(c, request("claude", "two").Candidates...)
	for _, tc := range []struct {
		providers []string
		accounts  []candidate
	}{
		{[]string{"codex", "claude"}, mixed},
		{[]string{"codex"}, mixed},
		{[]string{"claude"}, c},
		{[]string{"private-provider"}, c},
		{nil, c},
	} {
		if got := listPick(t, e, tc.providers, tc.accounts); got.Handled || got.Reject || got.AuthID != "" {
			t.Fatalf("ambiguous or unsupported request must stay with host: %+v", got)
		}
	}
}

func TestProviderListMixedBlock(t *testing.T) {
	e, _ := fixture()
	seed(e, "codex", "one", time.Hour).Weekly.Remaining = 0
	seed(e, "claude", "two", 2*time.Hour)
	c := append(request("codex", "one").Candidates, request("claude", "two").Candidates...)
	got := listPick(t, e, []string{"codex", "claude"}, c)
	if got.Handled || len(got.ExcludeCandidates) != 1 || got.ExcludeCandidates[0] != "one" {
		t.Fatal("mixed selection must delegate without the depleted account")
	}
}

func TestProviderListDiscovery(t *testing.T) {
	e, _ := fixture()
	a := seed(e, "codex", "blocked", time.Hour)
	a.Short.Remaining = 0
	c := request("codex", "blocked", "unknown").Candidates
	got := listPick(t, e, []string{"codex"}, c)
	if got.Handled || len(got.ExcludeCandidates) != 1 || got.ExcludeCandidates[0] != "blocked" {
		t.Fatalf("discovery lost an exclusion: %+v", got)
	}
	if got := listPick(t, e, []string{"codex"}, c[:1]); !got.Handled || !got.Reject {
		t.Fatalf("all blocked must reject: %+v", got)
	}
}

func selectionBody(t *testing.T, e *engine, path string) []byte {
	t.Helper()
	response := invoke(e, "management.handle", map[string]string{"Method": "GET", "Path": path})
	var env struct {
		Result struct {
			StatusCode int
			Body       []byte
		}
	}
	if json.Unmarshal(response, &env) != nil || env.Result.StatusCode != 200 {
		t.Fatal("missing management response")
	}
	return env.Result.Body
}

func TestProviderListDiagnostics(t *testing.T) {
	e, _ := fixture()
	e.cfg.Affinity = true
	c := request("codex", "private-account", "unknown").Candidates
	for i := 0; i < 70; i++ {
		listPick(t, e, []string{"codex"}, c)
	}
	meteredSample(t, e, "private-account", "private-model", "private-limit", 33, time.Hour)
	// Discovery of the unobserved account has its own test.
	e.get("codex", "unknown").Explored = e.now()
	listPick(t, e, []string{"codex"}, c)
	listPick(t, e, []string{"private-provider"}, c)
	e.cfg.Excluded = []string{e.label("codex", "private-account")}
	listPick(t, e, []string{"codex"}, c[:1])
	body := selectionBody(t, e, "/v0/management/quota-pilot/state")
	if strings.Contains(string(body), "private-") {
		t.Fatal("raw request data escaped into state")
	}
	var state struct {
		Selections []struct {
			Sequence, Offered, Eligible, BindingHits, Ranked int
			Shape, Provider, ModelLabel, Outcome, Selected   string
		}
	}
	if err := json.Unmarshal(body, &state); err != nil || len(state.Selections) != 64 {
		t.Fatal("expected 64 recent selections")
	}
	got := state.Selections
	s := got[61]
	if s.Sequence != 71 || s.Shape != "list" || s.Provider != "codex" || s.ModelLabel == "" ||
		s.Offered != 2 || s.Eligible != 2 || s.Ranked != 1 || s.BindingHits != 1 ||
		s.Outcome != "selected" || s.Selected != e.label("codex", "private-account") {
		t.Fatalf("unexpected selection diagnostics: %+v", s)
	}
	if got[60].Outcome != "discovery" || got[62].Outcome != "delegated" || got[63].Outcome != "rejected" ||
		got[62].Selected != "" || got[63].Selected != "" {
		t.Fatal("outcomes collapsed or a selection leaked across events")
	}
	public := string(selectionBody(t, e, "/v0/resource/plugins/quota-pilot/dashboard"))
	if strings.Contains(public, s.Selected) || strings.Contains(public, s.ModelLabel) {
		t.Fatal("public page exposes a selection")
	}
}
