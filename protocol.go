// Quota Pilot
// Copyright (c) 2026 Alexander Panasenko
// Contact: alex@prod.codes
// Author: https://prod.codes/about/
// Project: https://github.com/alex09x/quota-pilot

package main

import (
	"bytes"
	"crypto/sha256"
	_ "embed"
	"encoding/json"
	"gopkg.in/yaml.v3"
	"io"
	"math"
	"regexp"
	"strings"
)

//go:embed dashboard/index.html
var dashboard string

func envelope(v any) []byte { b, _ := json.Marshal(map[string]any{"ok": true, "result": v}); return b }
func failure() []byte {
	return []byte(`{"ok":false,"error":{"code":"invalid_request","message":"Invalid or unsupported plugin request"}}`)
}
func (e *engine) configure(raw []byte) bool {
	var r struct {
		ConfigYAML []byte `json:"config_yaml"`
	}
	if json.Unmarshal(raw, &r) != nil {
		return false
	}
	c := config{StaleSeconds: 900}
	d := yaml.NewDecoder(bytes.NewReader(r.ConfigYAML))
	d.KnownFields(true)
	if len(r.ConfigYAML) > 0 && d.Decode(&c) != nil {
		return false
	}
	if len(r.ConfigYAML) > 0 {
		var extra any
		if d.Decode(&extra) != io.EOF {
			return false
		}
	}
	if math.IsNaN(c.Reserve) || math.IsInf(c.Reserve, 0) || c.Reserve < 0 || c.Reserve >= 1 || c.StaleSeconds < 30 || c.StaleSeconds > 86400 || len(c.Excluded) > 256 || len(c.Priority) > 256 {
		return false
	}
	valid := regexp.MustCompile(`^(codex|claude)-[a-f0-9]{12}$`)
	for _, s := range c.Excluded {
		if !valid.MatchString(s) {
			return false
		}
	}
	for s := range c.Priority {
		if !valid.MatchString(s) {
			return false
		}
	}
	if c.LabelKey != e.cfg.LabelKey && len(e.accounts) > 0 {
		return false
	}
	if c.LabelKey != "" {
		e.salt = sha256.Sum256([]byte(c.LabelKey))
	}
	c.HostStore = nil
	if !c.Affinity {
		clear(e.sessions)
	}
	e.cfg = c
	return true
}
func registration() any {
	fields := []map[string]any{}
	for _, f := range []struct {
		n, t, d string
		v       any
	}{{"excluded", "array", "Excluded pseudonyms; persisted config requires stable label_key", []string{}}, {"account_priorities", "object", "Higher manual priority wins within host eligible candidates", map[string]int{}}, {"reserve", "number", "Remaining fraction reserved in each reported window", 0}, {"affinity", "boolean", "Keep an eligible account within the same session and priority", false}, {"stale_seconds", "integer", "Maximum passive signal age", 900}, {"label_key", "string", "Stable nonsecret pseudonym namespace; set before recording exclusions", ""}} {
		fields = append(fields, map[string]any{"Name": f.n, "Type": f.t, "Description": f.d, "Default": f.v})
	}
	return map[string]any{"schema_version": 12, "metadata": map[string]any{"Name": "Quota Pilot", "Version": "0.1.0", "Author": "Alexander Panasenko", "GitHubRepository": "https://github.com/alex09x/quota-pilot", "ConfigFields": fields}, "capabilities": map[string]bool{"scheduler": true, "usage_plugin": true, "management_api": true}}
}
func (e *engine) call(method string, raw []byte) []byte {
	e.mu.Lock()
	defer e.mu.Unlock()
	if e.closed {
		return failure()
	}
	switch method {
	case "plugin.register", "plugin.reconfigure":
		if !e.configure(raw) {
			return failure()
		}
		return envelope(registration())
	case "plugin.quiesce":
		return envelope(map[string]any{})
	case "plugin.shutdown":
		e.closed = true
		return envelope(map[string]any{})
	case "scheduler.pick":
		var r pickRequest
		if json.Unmarshal(raw, &r) != nil {
			return failure()
		}
		return envelope(e.pick(r))
	case "usage.handle":
		var r usage
		if json.Unmarshal(raw, &r) != nil {
			return failure()
		}
		e.observe(r)
		return envelope(map[string]any{})
	case "management.register":
		var r struct{ BasePath, ResourceBasePath string }
		if json.Unmarshal(raw, &r) != nil || r.BasePath != "/v0/management" || !strings.HasPrefix(r.ResourceBasePath, "/v0/resource/plugins/") || strings.ContainsAny(r.ResourceBasePath, "<>\"'\\") {
			return failure()
		}
		e.base = r.BasePath
		e.resource = r.ResourceBasePath
		return envelope(map[string]any{"routes": []any{map[string]any{"Method": "GET", "Path": e.base + "/quota-pilot/state"}}, "resources": []any{map[string]any{"Path": "/dashboard", "Menu": "Quota Pilot", "Description": "Passive quota scheduling and observations"}}})
	case "management.handle":
		var r struct{ Method, Path string }
		if json.Unmarshal(raw, &r) != nil {
			return failure()
		}
		if r.Method == "GET" && r.Path == e.resource+"/dashboard" {
			return response(200, "text/html; charset=utf-8", []byte(dashboard))
		}
		if r.Method == "GET" && r.Path == e.base+"/quota-pilot/state" {
			// Model names and raw IDs are intentionally omitted from diagnostic output.
			picks := map[string][]string{}
			for scope, label := range e.picks {
				p := strings.SplitN(scope, "\x00", 2)[0]
				decision := e.reasons[scope]
				if label != "" {
					decision = label + ": " + decision
				}
				picks[p] = append(picks[p], decision)
			}
			b, _ := json.Marshal(map[string]any{"Cards": e.cards(), "Picks": picks, "Selections": e.selections, "Config": e.cfg})
			return response(200, "application/json", b)
		}
		return response(404, "text/plain", []byte("Not found"))
	}
	return failure()
}
func response(code int, kind string, b []byte) []byte {
	return envelope(map[string]any{"StatusCode": code, "Headers": map[string][]string{"Content-Type": {kind}, "Cache-Control": {"no-store"}, "X-Content-Type-Options": {"nosniff"}, "Referrer-Policy": {"no-referrer"}}, "Body": b})
}
