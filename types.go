// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"sync"
	"time"
)

type config struct {
	HostEnabled  bool           `yaml:"enabled" json:"-"`
	HostPriority int            `yaml:"priority" json:"-"`
	HostStore    any            `yaml:"store" json:"-"`
	LabelKey     string         `yaml:"label_key" json:"-"`
	Excluded     []string       `yaml:"excluded" json:"excluded"`
	Priority     map[string]int `yaml:"account_priorities" json:"account_priorities"`
	Reserve      float64        `yaml:"reserve" json:"reserve"`
	Affinity     bool           `yaml:"affinity" json:"affinity"`
	StaleSeconds int            `yaml:"stale_seconds" json:"stale_seconds"`
}
type candidate struct {
	ID, Provider, Status string
	Priority             int
	Attributes           map[string]string
}
type sessionMetadata struct {
	Canonical string `json:"canonical_session_id"`
	Execution string `json:"execution_session_id"`
	Derived   string `json:"derived_session_id"`
	Caller    string `json:"caller_scope"`
}

type pickRequest struct {
	Options         struct{ Metadata sessionMetadata }
	Provider, Model string
	Providers       []string
	Candidates      []candidate
}
type pickResponse struct {
	ExcludeCandidates        []string
	AuthID                   string
	Handled, Reject          bool
	RejectReason, RejectCode string
	RejectHTTPStatus         int
}
type window struct {
	Remaining float64
	Reset, At time.Time
}
type sample struct {
	At        time.Time
	Remaining float64
	Reset     time.Time
}
type account struct {
	API             bool
	BudgetReason    string
	limits          *meteredLimits
	Limit           string
	Label, Provider string
	Weekly, Short   *window
	History         []sample
	BlockedUntil    time.Time
	LastSeen        time.Time
	Explored        time.Time
}
type engine struct {
	sequence       uint64
	selections     []selection
	sessions       map[[32]byte]string
	mu             sync.Mutex
	cfg            config
	accounts       map[string]*account
	winners        map[string]string
	picks          map[string]string
	reasons        map[string]string
	salt           [32]byte
	base, resource string
	closed         bool
	now            func() time.Time
}

func newEngine() *engine {
	e := &engine{accounts: map[string]*account{}, picks: map[string]string{}, reasons: map[string]string{}, base: "/v0/management", resource: "/v0/resource/plugins/quota-pilot", now: time.Now}
	e.sessions = make(map[[32]byte]string)
	e.winners = make(map[string]string)
	e.cfg.StaleSeconds = 900
	e.salt = sha256.Sum256([]byte("quota-pilot-pseudonyms-v1"))
	return e
}
func (e *engine) label(provider, id string) string {
	m := hmac.New(sha256.New, e.salt[:])
	m.Write([]byte(provider + "\x00" + id))
	return provider + "-" + hex.EncodeToString(m.Sum(nil)[:6])
}
func key(provider, id string) string { return provider + "\x00" + id }
func supported(p string) bool        { return p == "codex" || p == "claude" }
func (e *engine) get(provider, id string) *account {
	k := key(provider, id)
	a := e.accounts[k]
	if a == nil {
		if len(e.accounts) >= 256 {
			var oldest string
			var at time.Time
			for k, v := range e.accounts {
				if oldest == "" || v.LastSeen.Before(at) {
					oldest = k
					at = v.LastSeen
				}
			}
			delete(e.accounts, oldest)
		}
		a = &account{Label: e.label(provider, id), Provider: provider}
		e.accounts[k] = a
	}
	a.LastSeen = e.now()
	return a
}
