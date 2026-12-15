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

// Staleness ends ranking, but a depleted window still binds until its reset.
func (e *engine) availability(a *account, now time.Time) availability {
	if a == nil {
		return discover
	}
	if now.Before(a.BlockedUntil) || slices.Contains(e.cfg.Excluded, a.Label) {
		return blocked
	}
	fresh := a.Weekly != nil && a.Weekly.Reset.After(now)
	for _, w := range []*window{a.Weekly, a.Short} {
		if w == nil || !w.Reset.After(now) {
			continue
		}
		if w.Remaining <= e.cfg.Reserve {
			return blocked
		}
		if w.At.After(now) || now.Sub(w.At) > time.Duration(e.cfg.StaleSeconds)*time.Second {
			fresh = false
		}
	}
	if fresh {
		return rankable
	}
	return discover
}

func (e *engine) usable(a *account, now time.Time) bool {
	return e.availability(a, now) == rankable
}

type choice struct {
	id, label string
	priority  int
	reset     time.Time
}

func (c choice) before(other choice) bool {
	if c.priority != other.priority {
		return c.priority > other.priority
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
	var best, sticky choice
	var session [32]byte
	var bind bool
	if e.cfg.Affinity {
		session, bind = r.sessionKey()
	}
	unknown := false
	for _, c := range r.Candidates {
		if c.ID == "" {
			continue
		}
		if c.Provider != r.Provider || len(c.ID) > 512 || (c.Status != "" && c.Status != "active") {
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
		event.Eligible++
		if bucket != a {
			event.BindingHits++
		}
		a = bucket
		switch state {
		case discover:
			unknown = true
		case rankable:
			event.Ranked++
			current := choice{id: c.ID, label: a.Label, priority: e.cfg.Priority[a.Label], reset: a.Weekly.Reset}
			if best.id == "" || current.before(best) {
				best = current
			}
			if bind && e.sessions[session] == a.Label {
				sticky = current
			}
		}
	}
	if len(e.picks) >= 256 {
		clear(e.picks)
		clear(e.reasons)
	}
	if best.id == "" {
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
	reason := "Earliest weekly reset at the highest configured priority"
	if bind {
		if sticky.id != "" && sticky.priority == best.priority {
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
	e.picks[scope], e.reasons[scope] = best.label, reason
	return pickResponse{AuthID: best.id, Handled: true}
}
