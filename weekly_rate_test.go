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

func TestWeeklyRateWinner(t *testing.T) {
	e, _ := fixture()
	for _, p := range []string{"codex", "claude"} {
		c := request(p, "soon", "later").Candidates
		if p == "codex" {
			meteredSample(t, e, "soon", "private-model", "premium", 33, 160*time.Hour+1152*time.Second)
			meteredSample(t, e, "later", "private-model", "premium", 4, 161*time.Hour+1836*time.Second)
		} else {
			seed(e, p, "soon", 12*time.Hour).Weekly.Remaining = .30
			seed(e, p, "later", 120*time.Hour).Weekly.Remaining = .90
		}
		want := map[string]string{"codex": "later", "claude": "soon"}[p]
		for i := 0; i < 60; i++ {
			c[0], c[1] = c[1], c[0]
			got := listPick(t, e, []string{p}, c)
			if !got.Handled || got.Reject || got.AuthID != want {
				t.Fatalf("%s selection %d = %+v, want %s", p, i, got, want)
			}
			last := e.selections[len(e.selections)-1]
			if (p == "codex" && (last.PointsPerHour < .594 || last.PointsPerHour > .595)) ||
				(p == "claude" && last.PointsPerHour != 2.5) {
				t.Fatalf("%s unexpected hourly rate %v", p, last.PointsPerHour)
			}
		}
	}
}

func TestWeeklyRateMargin(t *testing.T) {
	e, _ := fixture()
	a := seed(e, "codex", "a", 100*time.Hour)
	b := seed(e, "codex", "b", 100*time.Hour)
	a.Weekly.Remaining, b.Weekly.Remaining = .50, .40
	r := request("codex", "a", "b")
	check := func(want string) {
		t.Helper()
		if got := e.pick(r); got.AuthID != want {
			t.Fatalf("got %q, want %q at remaining %v and %v", got.AuthID, want, a.Weekly.Remaining, b.Weekly.Remaining)
		}
	}
	check("a")
	b.Weekly.Remaining = .52
	check("a")
	b.Weekly.Remaining = .53
	check("b")
	a.Weekly.Remaining = .54
	check("b")
	e.cfg.Priority[a.Label] = 1
	check("a")
	e.cfg.Excluded = []string{a.Label}
	check("b")
}

func TestWeeklyRateFailover(t *testing.T) {
	for _, cause := range []string{"expired", "cooldown", "reserve", "short", "absent"} {
		t.Run(cause, func(t *testing.T) {
			e, now := fixture()
			a := seed(e, "codex", "a", 12*time.Hour)
			seed(e, "codex", "b", 120*time.Hour).Weekly.Remaining = .9
			a.Weekly.Remaining = .3
			r := request("codex", "a", "b")
			if e.pick(r).AuthID != "a" {
				t.Fatal("earlier window has the higher hourly rate")
			}
			switch cause {
			case "expired":
				a.Weekly.Reset = *now
				if got := e.pick(r); got.AuthID != "a" {
					t.Fatalf("a window past its reset needs one discovery request: %+v", got)
				}
			case "cooldown":
				a.BlockedUntil = now.Add(time.Minute)
			case "reserve":
				e.cfg.Reserve = .3
			case "short":
				a.Short.Remaining = 0
			case "absent":
				r.Candidates = r.Candidates[1:]
			}
			if got := e.pick(r); got.AuthID != "b" {
				t.Fatalf("incumbent survived %s: %+v", cause, got)
			}
		})
	}
}
