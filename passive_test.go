// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"encoding/json"
	"net/http"
	"slices"
	"strconv"
	"testing"
	"time"
)

// Read the wire response independently so an omitted field is visible to the test.
type discoveryDecision struct {
	AuthID            string
	Handled, Reject   bool
	ExcludeCandidates []string
}

func wirePick(t *testing.T, e *engine, session string, candidates ...candidate) discoveryDecision {
	t.Helper()
	meta := map[string]string{}
	if session != "" {
		meta["canonical_session_id"] = session
	}
	raw := invoke(e, "scheduler.pick", map[string]any{
		"Provider": "codex", "Model": "synthetic", "Candidates": candidates,
		"Options": map[string]any{"Metadata": meta},
	})
	var reply struct {
		OK     bool
		Result discoveryDecision
	}
	if err := json.Unmarshal(raw, &reply); err != nil || !reply.OK {
		t.Fatalf("invalid pick envelope: %s", raw)
	}
	return reply.Result
}

func primaryWeek(t *testing.T, e *engine, id string, used int, until time.Duration) {
	t.Helper()
	h := http.Header{
		"X-Codex-Primary-Window-Minutes":   {"10080"},
		"X-Codex-Primary-Used-Percent":     {strconv.Itoa(used)},
		"X-Codex-Primary-Reset-At":         {strconv.FormatInt(e.now().Add(until).Unix(), 10)},
		"X-Codex-Secondary-Window-Minutes": {"0"},
	}
	invoke(e, "usage.handle", usage{AuthID: id, Provider: "codex", RequestedAt: e.now(), ResponseHeaders: h})
}

func TestPassiveColdStart(t *testing.T) {
	e, _ := fixture()
	a := candidate{ID: "a", Provider: "codex", Status: "active"}
	if got := wirePick(t, e, "", a); got.Handled || got.Reject || got.AuthID != "" || len(got.ExcludeCandidates) != 0 {
		t.Fatalf("new account cannot acquire its first sample via host: %+v", got)
	}
	primaryWeek(t, e, "a", 20, 24*time.Hour)
	if got := wirePick(t, e, "", a); got.AuthID != "a" || !got.Handled || got.Reject {
		t.Fatalf("first weekly observation was ignored: %+v", got)
	}
}

func TestPassiveWeeklyOnly(t *testing.T) {
	e, _ := fixture()
	primaryWeek(t, e, "a", 20, 3*time.Hour)
	primaryWeek(t, e, "b", 80, time.Hour)
	c := request("codex", "a", "b", "c").Candidates
	if got := wirePick(t, e, "", c...); got.AuthID != "c" {
		t.Fatalf("unobserved account missed its discovery request: %+v", got)
	}
	if got := wirePick(t, e, "", c...); got.AuthID != "a" {
		t.Fatalf("weekly-only ranking did not choose the higher hourly rate: %+v", got)
	}
}

func TestPassiveMixedCandidates(t *testing.T) {
	e, now := fixture()
	e.cfg.Reserve = .10
	primaryWeek(t, e, "empty", 100, 4*time.Hour)
	primaryWeek(t, e, "reserve", 95, 4*time.Hour)
	limited := seed(e, "codex", "short", 6*time.Hour)
	limited.Short.Remaining = 0
	limited.Short.Reset = now.Add(time.Hour)
	e.cfg.Excluded = []string{e.label("codex", "excluded")}
	r := request("codex", "empty", "reserve", "short", "excluded", "disabled", "unknown")
	r.Candidates[4].Status = "disabled"
	for _, age := range []time.Duration{0, 20 * time.Minute} {
		*now = now.Add(age)
		got := wirePick(t, e, "", r.Candidates...)
		slices.Sort(got.ExcludeCandidates)
		if got.Handled || got.Reject || !slices.Equal(got.ExcludeCandidates, []string{"disabled", "empty", "excluded", "reserve", "short"}) {
			t.Errorf("host discovery must exclude all blocked candidates after %v: %+v", age, got)
		}
		if got := wirePick(t, e, "", r.Candidates[:5]...); !got.Handled || !got.Reject {
			t.Errorf("all blocked must reject: %+v", got)
		}
	}
	*now = now.Add(4 * time.Hour)
	if got := wirePick(t, e, "", r.Candidates[0]); got.Handled || len(got.ExcludeCandidates) != 0 {
		t.Fatalf("expired block should permit fresh passive evidence: %+v", got)
	}
}

func TestPassiveSessionIsolation(t *testing.T) {
	e, _ := fixture()
	e.cfg.Affinity = true
	seed(e, "codex", "a", 2*time.Hour)
	seed(e, "codex", "b", 4*time.Hour)
	c := request("codex", "a", "b").Candidates
	if got := wirePick(t, e, "first", c[1]); got.AuthID != "b" {
		t.Fatalf("single candidate pick: %+v", got)
	}
	for _, tc := range []struct{ session, want string }{{"second", "a"}, {"first", "b"}, {"", "a"}} {
		if got := wirePick(t, e, tc.session, c...); got.AuthID != tc.want {
			t.Errorf("session %q chose %q, want %q", tc.session, got.AuthID, tc.want)
		}
	}
}

func TestPassivePartialHeaders(t *testing.T) {
	e, now := fixture()
	primaryWeek(t, e, "a", 100, 4*time.Hour)
	*now = now.Add(time.Minute)
	invoke(e, "usage.handle", usage{
		AuthID: "a", Provider: "codex", RequestedAt: *now,
		ResponseHeaders: http.Header{"X-Codex-Active-Limit": {"other"}},
	})
	if got := e.pick(request("codex", "a")); !got.Reject {
		t.Fatalf("unrelated headers cleared an unexpired block: %+v", got)
	}
}

func TestPassiveExplicitShortBlock(t *testing.T) {
	e, now := fixture()
	seed(e, "claude", "a", 6*time.Hour)
	invoke(e, "usage.handle", usage{
		Provider: "claude", AuthID: "a", RequestedAt: *now,
		ResponseHeaders: http.Header{
			"Anthropic-Ratelimit-Unified-5h-Status": {"rejected"},
			"Anthropic-Ratelimit-Unified-5h-Reset":  {now.Add(time.Hour).Format(time.RFC3339)},
		},
	})
	*now = now.Add(20 * time.Minute)
	if got := e.pick(request("claude", "a")); !got.Reject {
		t.Fatalf("a stale weekly sample overrode an explicit live block: %+v", got)
	}
}
