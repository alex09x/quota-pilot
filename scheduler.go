// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"crypto/sha256"
	"encoding/json"
	"slices"
	"strings"
	"time"
)

type availability uint8

const (
	discover availability = iota
	blocked
	rankable
)

// A known weekly window ranks on its last sample until its reset. Only a request
// through the account refreshes that sample, so an old sample must not keep the
// account out of ranking while another account is fresh. A depleted window
// still binds until its reset.
func (e *engine) availability(a *account, now time.Time) availability {
	if a == nil {
		return discover
	}
	if now.Before(a.BlockedUntil) || slices.Contains(e.cfg.Excluded, a.Label) {
		return blocked
	}
	known := a.Weekly != nil && a.Weekly.Reset.After(now)
	for _, w := range []*window{a.Weekly, a.Short} {
		if w == nil || !w.Reset.After(now) {
			continue
		}
		if w.Remaining <= e.cfg.Reserve {
			return blocked
		}
		if w.At.After(now) {
			known = false
		}
	}
	if known {
		return rankable
	}
	return discover
}

func (e *engine) usable(a *account, now time.Time) bool {
	return e.availability(a, now) == rankable
}

// Cards tell a recent sample from an old one. Selection ranks both.
func (e *engine) fresh(a *account, now time.Time) bool {
	for _, w := range []*window{a.Weekly, a.Short} {
		if w != nil && w.Reset.After(now) && now.Sub(w.At) > time.Duration(e.cfg.StaleSeconds)*time.Second {
			return false
		}
	}
	return true
}

// Switch only when a same-priority challenger leads by more than five percent.
const switchMargin = 0.05

type choice struct {
	source       string
	budgetReason string
	undated      bool
	id, label    string
	priority     int
	rate         float64
	reset        time.Time
}

func (c choice) before(other choice) bool {
	if c.priority != other.priority {
		return c.priority > other.priority
	}
	if c.undated != other.undated {
		return !c.undated
	}
	if c.rate != other.rate {
		return c.rate > other.rate
	}
	if !c.reset.Equal(other.reset) {
		return c.reset.Before(other.reset)
	}
	return c.label < other.label
}

// Only session metadata participates. Neither the request nor the ID is retained.
func (r pickRequest) sessionKey() ([32]byte, bool) {
	m := r.Options.Metadata
	for _, field := range [][2]string{{"canonical", m.Canonical}, {"execution", m.Execution}, {"derived", m.Derived}} {
		if id := strings.TrimSpace(field[1]); id != "" {
			data, _ := json.Marshal([5]string{r.Provider, r.Model, m.Caller, field[0], id})
			return sha256.Sum256(data), true
		}
	}
	return [32]byte{}, false
}

func (e *engine) pick(r pickRequest) (result pickResponse) {
	now := e.now()
	provider, shape := r.providerScope()
	event := selection{
		At: now, Shape: shape, Provider: provider,
		ModelLabel: e.label("model", r.Model), Offered: len(r.Candidates),
	}
	defer func() { e.recordSelection(event, result) }()
	if provider == "" {
		if shape == "mixed" || shape == "inconsistent" {
			return e.delegateMixed(r, now)
		}
		return pickResponse{}
	}
	r.Provider = provider
	scope := key(provider, r.Model)
	var excluded []string
	var best, incumbent, sticky choice
	var session [32]byte
	var bind bool
	if e.cfg.Affinity {
		session, bind = r.sessionKey()
	}
	unknown := false
	var apis []string
	var subscriptionRanked bool
	var explore choice
	var explored *account
	stale := time.Duration(e.cfg.StaleSeconds) * time.Second
	for _, c := range r.Candidates {
		if c.ID == "" {
			continue
		}
		if c.Provider != r.Provider || len(c.ID) > 512 || disabled(c) {
			excluded = append(excluded, c.ID)
			continue
		}
		// A long candidate list must not evict observations during selection.
		a := e.accounts[key(c.Provider, c.ID)]
		if a == nil {
			a = &account{Label: e.label(c.Provider, c.ID), Provider: c.Provider}
			if len(e.accounts) < 256 {
				e.accounts[key(c.Provider, c.ID)] = a
			}
		}
		a.LastSeen = now
		budget, marked, budgetReason := apiBudget(c, now, e.cfg.Reserve)
		if marked {
			a.API = true
			a.Weekly, a.Short, a.History, a.limits = nil, nil, nil, nil
			a.BudgetReason = budgetReason
			apis = append(apis, c.ID)
			if budget.source == "" {
				excluded = append(excluded, c.ID)
				continue
			}
		} else if a.API {
			excluded = append(excluded, c.ID)
			continue
		}
		if e.availability(a, now) == blocked {
			excluded = append(excluded, c.ID)
			continue
		}
		bucket := a.forModel(r.Model)
		state := e.availability(bucket, now)
		if state == blocked {
			excluded = append(excluded, c.ID)
			continue
		}
		if marked {
			state = rankable
		}
		event.Eligible++
		if bucket != a {
			event.BindingHits++
		}
		a = bucket
		switch state {
		case discover:
			unknown = true
			if !marked && now.Sub(a.Explored) > stale && (explore.id == "" || a.Label < explore.label) {
				explore = choice{source: "subscription", id: c.ID, label: a.Label, priority: e.cfg.Priority[a.Label]}
				explored = a
			}
		case rankable:
			event.Ranked++
			// A rankable window is known, above reserve and has a future reset.
			current := budget
			current.id, current.label, current.priority = c.ID, a.Label, e.cfg.Priority[a.Label]
			if !marked {
				subscriptionRanked = true
				current.source = "subscription"
				current.rate = 100 * a.Weekly.Remaining / a.Weekly.Reset.Sub(now).Hours()
				current.reset = a.Weekly.Reset
			}
			if e.winners[scope] == a.Label {
				incumbent = current
			}
			if best.id == "" || current.before(best) {
				best = current
			}
			if bind && e.sessions[session] == a.Label {
				sticky = current
			}
		}
	}
	if _, seen := e.picks[scope]; !seen && len(e.picks) >= 256 {
		clear(e.winners)
		clear(e.picks)
		clear(e.reasons)
	}
	if unknown && !subscriptionRanked && (best.id == "" || best.priority <= 0) {
		for _, id := range apis {
			if !slices.Contains(excluded, id) {
				excluded = append(excluded, id)
			}
		}
		best = choice{}
	}
	// A subscription without a known window reports its quota only through a
	// request. While another subscription ranks, give it one real request per
	// stale_seconds, as after a restart or a weekly reset.
	if subscriptionRanked && explore.id != "" && explore.priority >= best.priority {
		explored.Explored = now
		reason := "subscription: Passive discovery of an account without a known weekly window"
		event.Source, event.Reason = explore.source, reason
		e.picks[scope], e.reasons[scope] = explore.label, reason
		return pickResponse{AuthID: explore.id, Handled: true}
	}
	if best.id == "" {
		delete(e.winners, scope)
		e.picks[scope] = ""
		if bind {
			delete(e.sessions, session)
		}
		if unknown {
			e.reasons[scope] = "Host selection for passive quota discovery"
			return pickResponse{ExcludeCandidates: excluded}
		}
		e.reasons[scope] = "No permitted account available"
		return pickResponse{Handled: true, Reject: true, RejectCode: "auth_unavailable", RejectHTTPStatus: 503, RejectReason: e.reasons[scope]}
	}
	reason := "Highest remaining fraction per hour at the winning priority"
	if incumbent.id != "" && incumbent.id != best.id && incumbent.priority == best.priority && incumbent.undated == best.undated &&
		best.rate <= incumbent.rate*(1+switchMargin) {
		best = incumbent
		reason = "Kept current winner within the 5% switching margin"
	}
	// A session-specific override must not become another session's incumbent.
	e.winners[scope] = best.label
	if bind {
		if sticky.id != "" && sticky.priority == best.priority && sticky.undated == best.undated {
			best = sticky
			reason = "Session affinity within the highest eligible priority"
		}
		if len(e.sessions) >= 256 && e.sessions[session] == "" {
			clear(e.sessions)
		}
		e.sessions[session] = best.label
	}
	if a := e.accounts[key(provider, best.id)]; a != nil {
		event.SelectedBinding = a.forModel(r.Model) != a
	}
	if best.undated {
		reason = "Undated budget fallback"
	}
	reason = best.source + ": " + reason
	if best.source == "api" {
		reason += " · " + best.budgetReason
	}
	event.Source = best.source
	if !best.undated {
		event.PointsPerHour = best.rate
	}
	event.Reason = reason
	e.picks[scope], e.reasons[scope] = best.label, reason
	return pickResponse{AuthID: best.id, Handled: true}
}
