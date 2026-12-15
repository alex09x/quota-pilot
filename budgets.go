// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"math"
	"strconv"
	"time"
)

// Only scheduler.pick candidates carry host-validated opt-in budget hints.
// Retain no raw attributes in state or diagnostics.
func apiBudget(c candidate, now time.Time, reserve float64) (choice, bool, string) {
	a := c.Attributes
	marked := false
	for k := range a {
		switch k {
		case "qp_budget_kind", "qp_budget_usd", "qp_balance_usd", "qp_reset_at", "qp_eligible":
			marked = true
		}
	}
	if !marked {
		return choice{}, false, ""
	}
	invalid := func(reason string) (choice, bool, string) { return choice{}, true, reason }
	if a["qp_budget_kind"] != "api" || a["qp_eligible"] != "true" {
		return invalid("API budget ineligible or missing eligibility")
	}
	budget, err := strconv.ParseFloat(a["qp_budget_usd"], 64)
	if err != nil || math.IsNaN(budget) || math.IsInf(budget, 0) || budget <= 0 {
		return invalid("invalid API budget")
	}
	balance, err := strconv.ParseFloat(a["qp_balance_usd"], 64)
	if err != nil || math.IsNaN(balance) || math.IsInf(balance, 0) || balance <= 0 {
		return invalid("invalid or depleted API balance")
	}
	fraction := math.Min(1, balance/budget)
	if fraction <= reserve {
		return invalid("API budget at reserve")
	}
	reset, present := a["qp_reset_at"]
	if !present {
		return invalid("missing API reset hint")
	}
	c0 := choice{source: "api", undated: reset == "", rate: 100 * fraction}
	if reset == "" {
		c0.budgetReason = "funded undated API fallback"
		return c0, true, c0.budgetReason
	}
	c0.reset, err = time.Parse(time.RFC3339, reset)
	if err != nil || !c0.reset.After(now) {
		return invalid("invalid or expired API reset")
	}
	c0.rate /= c0.reset.Sub(now).Hours()
	c0.budgetReason = "funded dated API budget"
	return c0, true, c0.budgetReason
}
