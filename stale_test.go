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

func cardState(e *engine, label string) string {
	for _, c := range e.cards() {
		if c.Label == label {
			return c.State
		}
	}
	return ""
}

// After a quiet hour the earlier reset must keep its turn even while the other
// subscription has a fresh sample: only a request through it can refresh its
// own sample.
func TestStaleSampleRanking(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			e, now := fixture()
			soon := seed(e, p, "soon", 108*time.Hour)
			later := seed(e, p, "later", 148*time.Hour)
			soon.Short, later.Short = nil, nil
			soon.Weekly.Remaining, later.Weekly.Remaining = .81, .77
			soon.Weekly.At = now.Add(-13 * time.Hour)
			c := request(p, "later", "soon").Candidates
			for i := 0; i < 4; i++ {
				c[0], c[1] = c[1], c[0]
				if got := listPick(t, e, []string{p}, c); !got.Handled || got.Reject || got.AuthID != "soon" {
					t.Fatalf("old sample of the earlier reset lost selection %d: %+v", i, got)
				}
			}
			if s := cardState(e, soon.Label); s != "last observed weekly quota" {
				t.Fatalf("old sample card state %q", s)
			}
			if s := cardState(e, later.Label); s != "fresh weekly quota" {
				t.Fatalf("fresh sample card state %q", s)
			}
			soon.Weekly.Remaining = 0
			if got := listPick(t, e, []string{p}, c); got.AuthID != "later" {
				t.Fatalf("an old depleted sample must still bind: %+v", got)
			}
			soon.Weekly.Remaining = .81
			soon.Weekly.At = now.Add(time.Minute)
			if got := listPick(t, e, []string{p}, c); got.AuthID != "later" {
				t.Fatalf("a future sample must not rank: %+v", got)
			}
		})
	}
}

// The host keeps "error" on an auth it still offers until a request through it
// succeeds. Excluding that status would block the account for good.
func TestHostErrorStatus(t *testing.T) {
	for _, p := range []string{"codex", "claude"} {
		t.Run(p, func(t *testing.T) {
			e, _ := fixture()
			seed(e, p, "a", 12*time.Hour).Weekly.Remaining = .3
			seed(e, p, "b", 120*time.Hour).Weekly.Remaining = .9
			c := request(p, "a", "b").Candidates
			c[0].Status, c[1].Status = "error", "error"
			if got := listPick(t, e, []string{p}, c); !got.Handled || got.Reject || got.AuthID != "a" {
				t.Fatalf("host error status blocked selection: %+v", got)
			}
			c[0].Status = "disabled"
			if got := listPick(t, e, []string{p}, c); got.AuthID != "b" {
				t.Fatalf("disabled candidate selected: %+v", got)
			}
			c[1].Status = " Disabled "
			if got := listPick(t, e, []string{p}, c); !got.Reject {
				t.Fatalf("all disabled candidates must be rejected: %+v", got)
			}
			cold := []candidate{{ID: "x", Provider: p, Status: "error"}, {ID: "y", Provider: p, Status: "refreshing"}}
			if got := listPick(t, e, []string{p}, cold); got.Handled || len(got.ExcludeCandidates) > 0 {
				t.Fatalf("unobserved candidates with a host status must go to discovery: %+v", got)
			}
		})
	}
	e, _ := fixture()
	mixed := []candidate{{ID: "x", Provider: "codex", Status: "error"}, {ID: "y", Provider: "claude", Status: "error"}}
	if got := listPick(t, e, []string{"codex", "claude"}, mixed); got.Handled || len(got.ExcludeCandidates) > 0 {
		t.Fatalf("mixed request excluded error status: %+v", got)
	}
	mixed[0].Status, mixed[1].Status = "disabled", "disabled"
	if got := listPick(t, e, []string{"codex", "claude"}, mixed); !got.Reject {
		t.Fatalf("mixed request ignored disabled status: %+v", got)
	}
}
