// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"slices"
	"strings"
	"time"
)

const selectionLimit = 64

// Only anonymous values and counts may cross the management boundary.
type selection struct {
	Source          string `json:",omitempty"`
	Sequence        uint64
	At              time.Time
	Shape           string
	Provider        string
	ModelLabel      string
	Offered         int
	Eligible        int
	BindingHits     int
	Ranked          int
	Outcome         string
	Selected        string
	SelectedBinding bool
	PointsPerHour   float64 `json:",omitempty"`
	Reason          string  `json:",omitempty"`
}

// CLIProxyAPI calls the mixed path even when it has only one provider.
func (r pickRequest) providerScope() (string, string) {
	if r.Provider != "" {
		if supported(r.Provider) {
			return r.Provider, "direct"
		}
		return "", "direct"
	}
	switch len(r.Providers) {
	case 0:
		return "", "missing"
	case 1:
		provider := r.Providers[0]
		if !supported(provider) {
			return "", "list"
		}
		for _, c := range r.Candidates {
			if c.Provider != provider {
				return "", "inconsistent"
			}
		}
		return provider, "list"
	default:
		return "", "mixed"
	}
}

// The host offers only candidates it can use now. After a failed request its
// status stays "error" until the next success, which only a pick can bring, so
// only an explicit disabled status excludes a candidate.
func disabled(c candidate) bool {
	return strings.EqualFold(strings.TrimSpace(c.Status), "disabled")
}

// Keep independent providers separate. Pass known blocks to the host without
// ranking one provider's weekly window against another provider's window.
func (e *engine) delegateMixed(r pickRequest, now time.Time) pickResponse {
	var excluded []string
	for _, c := range r.Candidates {
		if !supported(c.Provider) || c.ID == "" {
			continue
		}
		a := e.accounts[key(c.Provider, c.ID)]
		budget, marked, reason := apiBudget(c, now, e.cfg.Reserve)
		if marked {
			a = e.get(c.Provider, c.ID)
			a.API, a.BudgetReason = true, reason
			a.Weekly, a.Short, a.History, a.limits = nil, nil, nil, nil
		}
		deny := (marked && budget.source == "") || (a != nil && a.API && !marked) || disabled(c) || slices.Contains(e.cfg.Excluded, e.label(c.Provider, c.ID))
		if deny || a != nil && (e.availability(a, now) == blocked || e.availability(a.forModel(r.Model), now) == blocked) {
			excluded = append(excluded, c.ID)
		}
	}
	if len(excluded) > 0 && len(excluded) == len(r.Candidates) {
		return pickResponse{Handled: true, Reject: true, RejectHTTPStatus: 503, RejectCode: "auth_unavailable", RejectReason: "No permitted account available"}
	}
	return pickResponse{ExcludeCandidates: excluded}
}

func (e *engine) recordSelection(s selection, result pickResponse) {
	e.sequence++
	s.Sequence = e.sequence
	switch {
	case result.Reject:
		s.Outcome = "rejected"
	case result.Handled:
		s.Outcome = "selected"
		s.Selected = e.label(s.Provider, result.AuthID)
	case s.Provider != "":
		s.Outcome = "discovery"
	default:
		s.Outcome = "delegated"
	}
	if len(e.selections) == selectionLimit {
		copy(e.selections, e.selections[1:])
		e.selections = e.selections[:selectionLimit-1]
	}
	e.selections = append(e.selections, s)
}
