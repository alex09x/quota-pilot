// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"testing"
	"time"
)

func fixture() (*engine, *time.Time) {
	now := time.Date(2026, 12, 14, 12, 0, 0, 0, time.UTC)
	e := newEngine()
	e.cfg.Priority = map[string]int{}
	e.now = func() time.Time { return now }
	return e, &now
}
func seed(e *engine, p, id string, reset time.Duration) *account {
	a := e.get(p, id)
	a.Weekly = &window{Remaining: .6, Reset: e.now().Add(reset), At: e.now()}
	a.Short = &window{Remaining: .7, Reset: e.now().Add(time.Hour), At: e.now()}
	return a
}
func request(p string, ids ...string) pickRequest {
	r := pickRequest{Provider: p, Model: "synthetic"}
	for _, id := range ids {
		r.Candidates = append(r.Candidates, candidate{ID: id, Provider: p, Status: "active"})
	}
	return r
}
func TestStrictRouting(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			e, now := fixture()
			a := seed(e, p, "early", 2*time.Hour)
			seed(e, p, "late", 4*time.Hour)
			r := request(p, "late", "early")
			for i := 0; i < 3; i++ {
				if got := e.pick(r); got.AuthID != "early" {
					t.Fatalf("strict choice: %+v", got)
				}
			}
			if got := e.pick(request(p, "late")); got.AuthID != "late" {
				t.Fatal("selected ineligible account")
			}
			a.Short.Remaining = 0
			if got := e.pick(r); got.AuthID != "late" {
				t.Fatal("5h depletion ignored")
			}
			a.Short.Remaining = .7
			a.Weekly.Remaining = 0
			if got := e.pick(r); got.AuthID != "late" {
				t.Fatal("weekly depletion ignored")
			}
			a.Weekly.Remaining = .6
			e.cfg.Excluded = []string{a.Label}
			if got := e.pick(r); got.AuthID != "late" {
				t.Fatal("exclusion ignored")
			}
			e.cfg.Excluded = nil
			e.cfg.Priority[e.get(p, "late").Label] = 5
			if got := e.pick(r); got.AuthID != "late" {
				t.Fatal("priority ignored")
			}
			e.cfg.Priority = nil
			e.cfg.Reserve = .65
			if got := e.pick(r); !got.Reject {
				t.Fatal("reserve ignored")
			}
			e.cfg.Reserve = 0
			*now = now.Add(16 * time.Minute)
			if got := e.pick(r); got.Handled || len(got.ExcludeCandidates) > 0 {
				t.Fatal("stale quota should allow host discovery")
			}
		})
	}
}
func TestUnknownResetAndAffinity(t *testing.T) {
	e, now := fixture()
	e.cfg.Priority = map[string]int{}
	if got := e.pick(request("codex", "unknown")); got.Handled {
		t.Fatal("missing passive discovery")
	}
	a := seed(e, "codex", "a", 2*time.Hour)
	b := seed(e, "codex", "b", 4*time.Hour)
	r := request("codex", "a", "b")
	e.cfg.Affinity = true
	r.Options.Metadata.Canonical = "example"
	single := r
	single.Candidates = r.Candidates[1:]
	e.pick(single)
	if got := e.pick(r); got.AuthID != "b" {
		t.Fatal("affinity missing")
	}
	b.Short.Remaining = 0
	if got := e.pick(r); got.AuthID != "a" {
		t.Fatal("affinity bypassed eligibility")
	}
	e.cfg.Affinity = false
	a.Weekly.Reset = *now
	if got := e.pick(r); got.Handled || len(got.ExcludeCandidates) != 1 || got.ExcludeCandidates[0] != "b" {
		t.Fatal("rollover must delegate without depleted candidates")
	}
	a.Weekly.Reset = now.Add(3 * time.Hour)
	a.Weekly.At = *now
	if got := e.pick(r); got.AuthID != "a" {
		t.Fatal("fresh rollover unavailable")
	}
	a.Weekly.Reset = now.Add(2 * time.Hour)
	b.Weekly.Reset = a.Weekly.Reset
	b.Short.Remaining = .7
	x := e.pick(r)
	r.Candidates[0], r.Candidates[1] = r.Candidates[1], r.Candidates[0]
	if e.pick(r).AuthID != x.AuthID {
		t.Fatal("tie not deterministic")
	}
	if e.pick(request("other", "a")).Handled {
		t.Fatal("unrelated provider intercepted")
	}
	cross := request("claude", "a")
	if e.pick(cross).Handled {
		t.Fatal("provider isolation broken")
	}
}
