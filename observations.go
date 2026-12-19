// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"math"
	"net/http"
	"strconv"
	"strings"
	"time"
)

type usage struct {
	Provider, AuthID string
	Model, Alias     string
	RequestedAt      time.Time
	ResponseHeaders  http.Header
	Failed           bool
	Failure          struct{ StatusCode int }
}

func number(s string) (float64, bool) {
	v, err := strconv.ParseFloat(s, 64)
	return v, err == nil && !math.IsNaN(v) && !math.IsInf(v, 0)
}
func parseWindow(h http.Header, prefix string, now time.Time, codex bool) *window {
	suffix := "Utilization"
	scale := 1.0
	if codex {
		suffix = "Used-Percent"
		scale = 100
	}
	used, ok := number(h.Get(prefix + suffix))
	if !codex && strings.EqualFold(h.Get(prefix+"Status"), "rejected") {
		used, ok = scale, true
	}
	if !ok || used < 0 || used > scale {
		return nil
	}
	var reset time.Time
	if codex {
		if n, ok := number(h.Get(prefix + "Reset-At")); ok && n > 0 && n < 1e11 {
			reset = time.Unix(int64(n), 0)
		} else if n, ok := number(h.Get(prefix + "Reset-After-Seconds")); ok && n >= 0 && n <= 604800 {
			reset = now.Add(time.Duration(n) * time.Second)
		}
	} else {
		s := h.Get(prefix + "Reset")
		if n, ok := number(s); ok && n > 0 && n < 1e11 {
			reset = time.Unix(int64(n), 0)
		} else {
			reset, _ = time.Parse(time.RFC3339, s)
		}
	}
	if !reset.After(now) {
		return nil
	}
	return &window{Remaining: 1 - used/scale, Reset: reset, At: now}
}
func (e *engine) observe(u usage) {
	if !supported(u.Provider) || u.AuthID == "" || len(u.AuthID) > 512 {
		return
	}
	now := e.now()
	at := u.RequestedAt
	if at.IsZero() || at.After(now) || now.Sub(at) > time.Duration(e.cfg.StaleSeconds)*time.Second {
		return
	}
	a := e.get(u.Provider, u.AuthID)
	h := make(http.Header)
	for k, v := range u.ResponseHeaders {
		h[http.CanonicalHeaderKey(k)] = v
	}
	if a.API {
		if u.Failed && (u.Failure.StatusCode == 401 || u.Failure.StatusCode == 403 || u.Failure.StatusCode == 429) {
			a.BlockedUntil = now.Add(time.Duration(e.cfg.StaleSeconds) * time.Second)
		}
		return
	}
	var weekly, short *window
	if u.Provider == "codex" {
		// Read base windows independently. Unrelated headers cannot clear a block.
		for _, name := range []string{"Primary", "Secondary"} {
			prefix := "X-Codex-" + name + "-"
			w := parseWindow(h, prefix, at, true)
			switch h.Get(prefix + "Window-Minutes") {
			case "300":
				short = w
			case "10080":
				weekly = w
			}
		}
	} else {
		weekly = parseWindow(h, "Anthropic-Ratelimit-Unified-7d-", at, false)
		short = parseWindow(h, "Anthropic-Ratelimit-Unified-5h-", at, false)
	}
	if u.Failed && (u.Failure.StatusCode == 401 || u.Failure.StatusCode == 403) {
		a.BlockedUntil = now.Add(time.Duration(e.cfg.StaleSeconds) * time.Second)
	}
	denied := (u.Failed && u.Failure.StatusCode == 429) ||
		strings.EqualFold(h.Get("X-Codex-Allowed"), "false") ||
		strings.EqualFold(h.Get("X-Codex-Limit-Reached"), "true") ||
		strings.EqualFold(h.Get("Anthropic-Ratelimit-Unified-Status"), "rejected") ||
		(short == nil && strings.EqualFold(h.Get("Anthropic-Ratelimit-Unified-5h-Status"), "rejected")) ||
		(weekly == nil && strings.EqualFold(h.Get("Anthropic-Ratelimit-Unified-7d-Status"), "rejected"))
	if weekly == nil && short == nil && !denied {
		return
	}
	a = a.meter(u, h.Get("X-Codex-Active-Limit"))
	if a == nil {
		return
	}
	if denied {
		a.BlockedUntil = now.Add(time.Duration(e.cfg.StaleSeconds) * time.Second)
	}
	if weekly != nil && (a.Weekly == nil || !at.Before(a.Weekly.At)) {
		a.Weekly = weekly
		s := sample{At: at, Remaining: weekly.Remaining, Reset: weekly.Reset}
		if n := len(a.History); n > 0 && a.History[n-1].At.Unix()/300 == at.Unix()/300 && a.History[n-1].Reset.Equal(s.Reset) {
			a.History[n-1] = s
		} else {
			a.History = append(a.History, s)
		}
	}
	if short != nil && (a.Short == nil || !short.At.Before(a.Short.At)) {
		a.Short = short
	}
	cutoff := now.Add(-24 * time.Hour)
	start := 0
	for start < len(a.History) && a.History[start].At.Before(cutoff) {
		start++
	}
	if len(a.History)-start > 300 {
		start = len(a.History) - 300
	}
	a.History = append([]sample(nil), a.History[start:]...)
}

type card struct {
	Source, BudgetReason   string
	Label, Provider, State string
	Limit                  string
	Weekly, Short          *window
	History                []sample
	Rates                  map[string]*float64
	Runout                 *time.Time
	UnusedAtReset          *float64
	Excluded               bool
	Priority               int
}

func (e *engine) cards() []card {
	out := []card{}
	now := e.now()
	for _, a := range e.views() {
		c := card{Label: a.Label, Limit: a.Limit, Provider: a.Provider, State: "unknown or stale", Weekly: a.Weekly, Short: a.Short, History: a.History, Rates: map[string]*float64{}, Priority: e.cfg.Priority[a.Label]}
		switch e.availability(a, now) {
		case rankable:
			c.State = "fresh weekly quota"
			if !e.fresh(a, now) {
				c.State = "last observed weekly quota"
			}
		case blocked:
			c.State = "blocked or excluded"
		case discover:
			c.State = "awaiting passive quota data"
		}
		if a.API {
			c.Source, c.BudgetReason, c.State = "api", a.BudgetReason, a.BudgetReason
		} else {
			c.Source = "subscription"
		}
		for _, s := range e.cfg.Excluded {
			if s == a.Label {
				c.Excluded = true
			}
		}
		for _, hours := range []int{1, 3, 6, 24} {
			name := strconv.Itoa(hours) + "h"
			c.Rates[name] = nil
			if a.Weekly == nil {
				continue
			}
			var first *sample
			for i := range a.History {
				s := &a.History[i]
				if s.Reset.Equal(a.Weekly.Reset) && !s.At.Before(now.Add(-time.Duration(hours)*time.Hour)) {
					first = s
					break
				}
			}
			if first == nil {
				continue
			}
			dt := a.Weekly.At.Sub(first.At).Hours()
			if dt < 0.05 {
				continue
			}
			rate := (first.Remaining - a.Weekly.Remaining) / dt
			if rate < 0 {
				continue
			}
			c.Rates[name] = &rate
		}
		if r := c.Rates["3h"]; r != nil && *r > 0 && e.usable(a, now) {
			remaining := math.Max(0, a.Weekly.Remaining-*r*now.Sub(a.Weekly.At).Hours())
			duration := remaining / *r
			if duration < 24*365 {
				t := now.Add(time.Duration(duration * float64(time.Hour)))
				c.Runout = &t
			}
			unused := math.Max(0, remaining-*r*a.Weekly.Reset.Sub(now).Hours())
			c.UnusedAtReset = &unused
		}
		out = append(out, c)
	}
	return out
}
