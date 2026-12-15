// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"strings"
	"time"
)

// The named window is shared by models that were actually observed on that
// limit. Other models must not borrow its reset, history or remaining balance.
type limitBinding struct {
	account *account
	at      time.Time
}

type meteredLimits struct {
	pools  map[[32]byte]*account
	models map[[32]byte]limitBinding
}

func digest(s string) [32]byte {
	return sha256.Sum256([]byte(strings.TrimSpace(s)))
}

func (a *account) forModel(model string) *account {
	if a.limits != nil {
		if b, ok := a.limits.models[digest(model)]; ok {
			return b.account
		}
	}
	return a
}

// Call only for actual quota or denial signals. An isolated active-limit
// header must not replace the model's last known binding.
func (a *account) meter(u usage, name string) *account {
	if u.Provider != "codex" {
		return a
	}
	name = strings.TrimSpace(name)
	if name == "" {
		if current := a.forModel(u.Model); current != a {
			return current
		}
		if u.Alias != "" {
			return a.forModel(u.Alias)
		}
		return a
	}
	if a.limits == nil {
		a.limits = &meteredLimits{pools: make(map[[32]byte]*account), models: make(map[[32]byte]limitBinding)}
	}
	idx := a.limits
	k := digest(name)
	bucket := idx.pools[k]
	if bucket == nil {
		if len(idx.pools) >= 8 {
			return nil
		}
		bucket = &account{Provider: a.Provider, Label: a.Label, Limit: "limit-" + hex.EncodeToString(k[:4])}
		idx.pools[k] = bucket
	}
	for _, model := range []string{u.Model, u.Alias} {
		if model == "" && (u.Model != "" || u.Alias != "") {
			continue
		}
		m := digest(model)
		old, known := idx.models[m]
		if (known && u.RequestedAt.Before(old.at)) || (!known && len(idx.models) >= 64) {
			continue
		}
		idx.models[m] = limitBinding{account: bucket, at: u.RequestedAt}
	}
	return bucket
}

func (e *engine) views() []*account {
	var out []*account
	for _, a := range e.accounts {
		if a.limits == nil || a.Weekly != nil || a.Short != nil || !a.BlockedUntil.IsZero() {
			out = append(out, a)
		}
		if a.limits != nil {
			for _, b := range a.limits.pools {
				out = append(out, b)
			}
		}
	}
	return out
}
