// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"encoding/json"
	"slices"
	"strings"
	"testing"
	"time"
)

func budgetCandidate(p, id, balance, reset string) candidate {
	return candidate{ID: id, Provider: p, Attributes: map[string]string{
		"qp_budget_kind": "api", "qp_budget_usd": "200", "qp_balance_usd": balance,
		"qp_reset_at": reset, "qp_eligible": "true",
	}}
}

func TestCommonPoolRanking(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			e, now := fixture()
			seed(e, p, "sub", 10*time.Hour)
			r := request(p, "sub")
			r.Candidates = append(r.Candidates, budgetCandidate(p, "api", "200", now.Add(10*time.Hour).Format(time.RFC3339)))
			// Use the real wire picker, including a single-provider list.
			r.Provider, r.Providers = "", []string{p}
			pick := func() pickResponse {
				b, _ := json.Marshal(r)
				var result struct{ Result pickResponse }
				if err := json.Unmarshal(e.call("scheduler.pick", b), &result); err != nil {
					t.Fatal(err)
				}
				return result.Result
			}
			if got := pick(); got.AuthID != "api" {
				t.Fatalf("funded API: %+v", got)
			}
			r.Candidates[1].Attributes["qp_balance_usd"] = "125"
			if got := pick(); got.AuthID != "api" {
				t.Fatalf("margin: %+v", got)
			}
			r.Candidates[1].Attributes["qp_balance_usd"] = "100"
			if got := pick(); got.AuthID != "sub" {
				t.Fatalf("spend reversal: %+v", got)
			}
			r.Candidates[1].Attributes["qp_reset_at"] = ""
			if got := pick(); got.AuthID != "sub" {
				t.Fatalf("undated: %+v", got)
			}
			e.cfg.Priority[e.label(p, "api")] = 10
			if got := pick(); got.AuthID != "api" {
				t.Fatalf("priority: %+v", got)
			}
			e.cfg.Priority[e.label(p, "api")] = 0
			e.accounts[key(p, "sub")].Weekly.Remaining = 0
			if got := pick(); got.AuthID != "api" {
				t.Fatalf("depleted subscription: %+v", got)
			}
			headers := codexHeaders(*now, .8, now.Add(time.Hour))
			if p == "claude" {
				headers = map[string][]string{"Anthropic-Ratelimit-Unified-7d-Utilization": {"0.2"}, "Anthropic-Ratelimit-Unified-7d-Reset": {now.Add(time.Hour).Format(time.RFC3339)}}
			}
			e.observe(usage{Provider: p, AuthID: "api", RequestedAt: *now, ResponseHeaders: headers})
			if a := e.accounts[key(p, "api")]; a.Weekly != nil || a.Short != nil || len(a.History) != 0 {
				t.Fatal("API polluted subscription snapshot")
			}
		})
	}
}

func TestCommonPoolSafety(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			for _, bad := range []struct{ k, v string }{
				{"qp_eligible", ""}, {"qp_eligible", "false"}, {"qp_budget_usd", "NaN"},
				{"qp_budget_usd", "0"}, {"qp_balance_usd", "0"}, {"qp_balance_usd", "-1"},
				{"qp_balance_usd", "Inf"}, {"qp_balance_usd", "garbage"}, {"qp_reset_at", "past"},
			} {
				e, now := fixture()
				seed(e, p, "sub", time.Hour)
				c := budgetCandidate(p, "api", "200", now.Add(time.Hour).Format(time.RFC3339))
				c.Attributes[bad.k] = bad.v
				r := request(p, "sub")
				r.Candidates = append(r.Candidates, c)
				if got := e.pick(r); got.AuthID != "sub" {
					t.Fatalf("%s=%s: %+v", bad.k, bad.v, got)
				}
				r.Provider = ""
				r.Providers = []string{"codex", "claude"}
				if got := e.pick(r); !slices.Contains(got.ExcludeCandidates, "api") {
					t.Fatalf("delegated unsafe budget: %+v", got)
				}
			}
		})
	}
}

func TestCommonPoolDiscoveryAndIsolation(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			e, now := fixture()
			r := request(p, "sub")
			c := budgetCandidate(p, "api", "200", now.Add(time.Hour).Format(time.RFC3339))
			c.Attributes["untrusted"] = "synthetic-private-marker"
			r.Candidates = append(r.Candidates, c)
			if got := e.pick(r); got.Handled || !slices.Contains(got.ExcludeCandidates, "api") {
				t.Fatalf("cold discovery: %+v", got)
			}
			r.Candidates = []candidate{c}
			if got := e.pick(r); got.AuthID != "api" {
				t.Fatalf("API only: %+v", got)
			}
			e.accounts[key(p, "api")].BlockedUntil = now.Add(time.Hour)
			if got := e.pick(r); !got.Reject {
				t.Fatalf("cooldown: %+v", got)
			}
			e.accounts[key(p, "api")].BlockedUntil = time.Time{}
			r.Candidates[0].Attributes["qp_reset_at"] = now.Add(-time.Second).Format(time.RFC3339)
			if got := e.pick(r); !got.Reject {
				t.Fatalf("expired: %+v", got)
			}
			r.Candidates[0].Attributes["qp_reset_at"] = ""
			e.pick(r)
			data, _ := json.Marshal(struct {
				Cards      []card
				Selections []selection
			}{e.cards(), e.selections})
			if strings.Contains(string(data), "synthetic-private-marker") || strings.Contains(string(data), "qp_balance_usd") || strings.Contains(string(data), "AuthID") {
				t.Fatal("diagnostic leak")
			}
			if strings.Contains(dashboard, "synthetic-private-marker") {
				t.Fatal("public asset leak")
			}
		})
	}
}

func TestCommonPoolProviderAndModelBoundaries(t *testing.T) {
	e, now := fixture()
	r := pickRequest{Providers: []string{"codex", "claude"}, Model: "synthetic", Candidates: []candidate{
		budgetCandidate("codex", "api-a", "200", now.Add(time.Hour).Format(time.RFC3339)),
		budgetCandidate("claude", "api-b", "100", now.Add(time.Hour).Format(time.RFC3339)),
	}}
	if got := e.pick(r); got.Handled || got.AuthID != "" {
		t.Fatalf("mixed provider ranking: %+v", got)
	}
	r.Provider = "codex"
	r.Providers = nil
	if got := e.pick(r); got.AuthID != "api-a" {
		t.Fatalf("provider isolation: %+v", got)
	}
	r.Model = "api/synthetic"
	r.Candidates = r.Candidates[:1]
	if got := e.pick(r); got.AuthID != "api-a" {
		t.Fatalf("single prefixed API: %+v", got)
	}
	if last := e.selections[len(e.selections)-1]; last.PointsPerHour != 100 || last.Source != "api" {
		t.Fatal("dated API budget lost its hourly rate")
	}
	r.Candidates[0].Attributes["qp_reset_at"] = ""
	if got := e.pick(r); got.AuthID != "api-a" {
		t.Fatalf("undated fallback: %+v", got)
	}
	if last := e.selections[len(e.selections)-1]; last.PointsPerHour != 0 || last.Source != "api" {
		t.Fatal("undated API budget reported a fictional hourly rate")
	}
	r.Candidates[0].Attributes["qp_balance_usd"] = "0"
	if got := e.pick(r); !got.Reject {
		t.Fatalf("zero fallback: %+v", got)
	}
}
