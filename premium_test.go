// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"encoding/json"
	"strconv"
	"testing"
	"time"
)

func meteredSample(t *testing.T, e *engine, id, model, limit string, used int, reset time.Duration) {
	t.Helper()
	body := invoke(e, "usage.handle", map[string]any{
		"Provider": "codex", "Model": model, "AuthID": id, "RequestedAt": e.now(),
		"ResponseHeaders": map[string][]string{
			"X-Codex-Active-Limit":             {limit},
			"X-Codex-Primary-Window-Minutes":   {"10080"},
			"X-Codex-Primary-Used-Percent":     {strconv.Itoa(used)},
			"X-Codex-Primary-Reset-At":         {strconv.FormatInt(e.now().Add(reset).Unix(), 10)},
			"X-Codex-Secondary-Window-Minutes": {"0"},
		},
	})
	var reply struct{ OK bool }
	if err := json.Unmarshal(body, &reply); err != nil || !reply.OK {
		t.Fatalf("usage.handle rejected a synthetic sample: %s", body)
	}
}

func TestPremiumCodexWire(t *testing.T) {
	e, _ := fixture()
	c := request("codex", "one", "two").Candidates
	if got := wirePick(t, e, "", c...); got.Handled || len(got.ExcludeCandidates) != 0 {
		t.Errorf("expected passive startup with both candidates: %+v", got)
	}
	meteredSample(t, e, "one", "synthetic", "premium", 11, 72*time.Hour)
	meteredSample(t, e, "two", "synthetic", "premium", 86, 24*time.Hour)
	if got := wirePick(t, e, "", c...); !got.Handled || got.AuthID != "two" || got.Reject {
		t.Errorf("expected earlier weekly reset on second account: %+v", got)
	}
	cards := e.cards()
	if len(cards) != 2 {
		t.Fatalf("expected two accounts, got %d cards", len(cards))
	}
	for _, c := range cards {
		if c.Weekly == nil || c.Short != nil || len(c.History) != 1 {
			t.Errorf("lost weekly-only observations for %s", c.Label)
		}
	}
}

func TestPremiumModelIsolation(t *testing.T) {
	e, now := fixture()
	meteredSample(t, e, "one", "synthetic", "premium", 100, 24*time.Hour)
	r := request("codex", "one")
	r.Model = "other"
	if got := e.pick(r); got.Handled {
		t.Errorf("unknown model inherited another model's limit: %+v", got)
	}
	*now = now.Add(time.Minute)
	meteredSample(t, e, "one", "other", "separate", 20, 2*time.Hour)
	if got := e.pick(r); got.AuthID != "one" {
		t.Errorf("distinct healthy limit lost: %+v", got)
	}
	r.Model = "synthetic"
	if got := e.pick(r); !got.Handled || !got.Reject {
		t.Errorf("unrelated observation lifted a known premium block: %+v", got)
	}
}

func TestPremiumShortAndAlias(t *testing.T) {
	e, now := fixture()
	meteredSample(t, e, "one", "synthetic", "premium", 50, 24*time.Hour)
	*now = now.Add(time.Minute)
	invoke(e, "usage.handle", map[string]any{
		"Provider": "codex", "Model": "same-pool", "Alias": "alternate", "AuthID": "one", "RequestedAt": *now,
		"ResponseHeaders": map[string][]string{
			"X-Codex-Active-Limit":             {"premium"},
			"X-Codex-Secondary-Window-Minutes": {"300"},
			"X-Codex-Secondary-Used-Percent":   {"100"},
			"X-Codex-Secondary-Reset-At":       {strconv.FormatInt(now.Add(time.Hour).Unix(), 10)},
		},
	})
	for _, model := range []string{"synthetic", "same-pool", "alternate"} {
		r := request("codex", "one")
		r.Model = model
		if got := e.pick(r); !got.Reject {
			t.Errorf("shared short-window block missing for %q: %+v", model, got)
		}
	}
}
