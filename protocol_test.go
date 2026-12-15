// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"encoding/json"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func invoke(e *engine, m string, v any) []byte { b, _ := json.Marshal(v); return e.call(m, b) }
func TestConfigAndManagement(t *testing.T) {
	e, _ := fixture()
	cfg := func(s string) []byte {
		return invoke(e, "plugin.reconfigure", map[string]any{"config_yaml": []byte(s)})
	}
	if !strings.Contains(string(cfg("reserve: 0.1\naffinity: true\nlabel_key: stable\n")), `"ok":true`) {
		t.Fatal("valid config rejected")
	}
	if !strings.Contains(string(cfg("reserve: 2")), `"ok":false`) || e.cfg.Reserve != .1 {
		t.Fatal("invalid config not atomic")
	}
	if !strings.Contains(string(cfg("typo: true")), `"ok":false`) {
		t.Fatal("unknown config accepted")
	}
	invoke(e, "management.register", map[string]string{"BasePath": "/v0/management", "ResourceBasePath": "/v0/resource/plugins/custom"})
	seed(e, "codex", "SECRET-RAW-ID", time.Hour)
	for _, path := range []string{"/v0/resource/plugins/custom/dashboard", "/v0/management/quota-pilot/state"} {
		b := invoke(e, "management.handle", map[string]string{"Method": "GET", "Path": path})
		var env struct {
			Result struct {
				StatusCode int
				Body       []byte
			}
		}
		if json.Unmarshal(b, &env) != nil || env.Result.StatusCode != 200 {
			t.Fatal("management failed")
		}
		if strings.Contains(string(env.Result.Body), "SECRET-RAW-ID") {
			t.Fatal("raw ID disclosed")
		}
		if strings.Contains(path, "resource") {
			page := string(env.Result.Body)
			if strings.Contains(page, e.label("codex", "SECRET-RAW-ID")) {
				t.Fatal("public account data")
			}
			if !strings.Contains(page, "five-hour window applies when reported") || !strings.Contains(page, "/v0/management/quota-pilot/state") {
				t.Fatal("public page must explain weekly-only startup and load protected state")
			}
		}
	}
	if !strings.Contains(string(cfg("label_key: changed")), `"ok":false`) {
		t.Fatal("live label namespace changed")
	}
	if !strings.Contains(string(e.call("scheduler.pick", []byte("{"))), `"ok":false`) {
		t.Fatal("invalid JSON")
	}
	invoke(e, "plugin.shutdown", map[string]any{})
	if !strings.Contains(string(invoke(e, "scheduler.pick", request("codex", "a"))), `"ok":false`) {
		t.Fatal("shutdown ignored")
	}
}

func TestHostRuntimeConfig(t *testing.T) {
	e, _ := fixture()
	b := invoke(e, "plugin.register", map[string]any{"config_yaml": []byte("enabled: true\npriority: 1\naccount_priorities: {}\nreserve: 0\n")})
	if !strings.Contains(string(b), `"ok":true`) {
		t.Fatalf("host runtime config rejected: %s", b)
	}
}
func codexHeaders(now time.Time, remaining float64, reset time.Time) http.Header {
	return http.Header{"X-Codex-Primary-Used-Percent": {strconv.FormatFloat((1-remaining)*100, 'f', 2, 64)}, "X-Codex-Primary-Window-Minutes": {"10080"}, "X-Codex-Primary-Reset-At": {strconv.FormatInt(reset.Unix(), 10)}, "X-Codex-Secondary-Used-Percent": {"10"}, "X-Codex-Secondary-Window-Minutes": {"300"}, "X-Codex-Secondary-Reset-At": {strconv.FormatInt(now.Add(time.Hour).Unix(), 10)}}
}
func TestPassiveObservations(t *testing.T) {
	e, now := fixture()
	reset := now.Add(24 * time.Hour)
	for i := 0; i < 25; i++ {
		u := usage{Provider: "codex", AuthID: "a", RequestedAt: *now, ResponseHeaders: codexHeaders(*now, 1-float64(i)*.01, reset)}
		invoke(e, "usage.handle", u)
		*now = now.Add(5 * time.Minute)
	}
	cards := e.cards()
	if len(cards) != 1 || cards[0].Rates["3h"] == nil || cards[0].Runout == nil || cards[0].UnusedAtReset == nil {
		t.Fatalf("missing projection: %+v", cards)
	}
	old := usage{Provider: "codex", AuthID: "a", RequestedAt: now.Add(-time.Hour), ResponseHeaders: codexHeaders(*now, 1, reset)}
	e.observe(old)
	if e.accounts[key("codex", "a")].Weekly.Remaining > .8 {
		t.Fatal("out of order replaced state")
	}
	h := http.Header{"Anthropic-Ratelimit-Unified-7d-Utilization": {"0.3"}, "Anthropic-Ratelimit-Unified-7d-Reset": {reset.Format(time.RFC3339)}, "Anthropic-Ratelimit-Unified-5h-Utilization": {"0.4"}, "Anthropic-Ratelimit-Unified-5h-Reset": {now.Add(time.Hour).Format(time.RFC3339)}}
	e.observe(usage{Provider: "claude", AuthID: "b", RequestedAt: *now, ResponseHeaders: h})
	if e.pick(request("claude", "b")).AuthID != "b" {
		t.Fatal("Claude header decoding")
	}
	h.Set("Anthropic-Ratelimit-Unified-7d-Utilization", "NaN")
	if parseWindow(h, "Anthropic-Ratelimit-Unified-7d-", *now, false) != nil {
		t.Fatal("NaN admitted")
	}
	u := usage{Provider: "codex", AuthID: "a", RequestedAt: *now, Failed: true}
	u.Failure.StatusCode = 429
	e.observe(u)
	if !e.pick(request("codex", "a")).Reject {
		t.Fatal("429 ignored")
	}
	for i := 0; i < 300; i++ {
		seed(e, "codex", strconv.Itoa(i), time.Hour)
	}
	if len(e.accounts) > 256 {
		t.Fatal("account bound exceeded")
	}
}
