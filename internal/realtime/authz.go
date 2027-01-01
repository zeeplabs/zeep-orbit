// Package realtime implements per-app pub/sub channels over WebSocket
// (.specs/features/realtime-channels). This file is channel authorization: it
// is pure, with no I/O, so every message can be checked in memory.
package realtime

import (
	"errors"
	"fmt"
	"slices"
	"strings"
)

// Action is something a connection asks to do on a channel.
type Action string

// The three actions are granted independently.
const (
	ActionJoin      Action = "join"
	ActionPublish   Action = "publish"
	ActionSubscribe Action = "subscribe"
)

// PrincipalKind is what kind of caller a connection authenticated as.
type PrincipalKind string

// A user holds an end-user JWT; a service holds an app token.
const (
	PrincipalUser    PrincipalKind = "user"
	PrincipalService PrincipalKind = "service"
)

// Principal is the authenticated identity behind a connection.
type Principal struct {
	Kind   PrincipalKind
	UserID string
	Role   string
}

// Rule allows actions on the channels matching Pattern. Rules only allow:
// with no matching rule the answer is no.
//
// Pattern segments, separated by ':', are a literal, {uid} (the caller's own
// user id) or * (one segment; as the last segment, one or more).
//
// Every rule declares exactly one scope, so nothing is opened by omission:
// {uid} in the pattern (owner), Roles, or Public (any authenticated principal
// of the app, never anonymous).
type Rule struct {
	Pattern string
	Actions []Action
	// Principals defaults to users only.
	Principals []PrincipalKind
	Roles      []string
	Public     bool
}

// Policy is a validated rule set.
type Policy struct{ rules []compiledRule }

type compiledRule struct {
	segments []string
	Rule
}

const (
	maxChannelLen = 256
	maxSegmentLen = 64
	maxSegments   = 8

	uidSegment  = "{uid}"
	starSegment = "*"
)

// CompileRules validates rules and prepares them for matching.
func CompileRules(rules []Rule) (Policy, error) {
	p := Policy{rules: make([]compiledRule, 0, len(rules))}
	for _, r := range rules {
		segments, err := parseRule(r)
		if err != nil {
			return Policy{}, fmt.Errorf("realtime: rule %q: %w", r.Pattern, err)
		}
		if len(r.Principals) == 0 {
			r.Principals = []PrincipalKind{PrincipalUser}
		}
		p.rules = append(p.rules, compiledRule{segments: segments, Rule: r})
	}
	return p, nil
}

func parseRule(r Rule) ([]string, error) {
	if len(r.Pattern) > maxChannelLen {
		return nil, errors.New("pattern is too long")
	}
	segments := strings.Split(r.Pattern, ":")
	if len(segments) > maxSegments {
		return nil, errors.New("pattern has too many segments")
	}
	owner := false
	for _, s := range segments {
		switch {
		case s == uidSegment:
			owner = true
		case s == starSegment, validSegment(s):
		default:
			return nil, fmt.Errorf("invalid segment %q", s)
		}
	}

	if len(r.Actions) == 0 {
		return nil, errors.New("at least one action is required")
	}
	for _, a := range r.Actions {
		if a != ActionJoin && a != ActionPublish && a != ActionSubscribe {
			return nil, fmt.Errorf("unknown action %q", a)
		}
	}
	for _, k := range r.Principals {
		if k != PrincipalUser && k != PrincipalService {
			return nil, fmt.Errorf("unknown principal %q", k)
		}
	}
	if slices.Contains(r.Roles, "") {
		return nil, errors.New("role must not be empty")
	}

	scopes := 0
	for _, declared := range []bool{owner, len(r.Roles) > 0, r.Public} {
		if declared {
			scopes++
		}
	}
	if scopes != 1 {
		return nil, errors.New("exactly one of {uid} in the pattern, roles or public is required")
	}
	// An app token has neither a user id nor a role, so such a rule could
	// never match it.
	if !r.Public && slices.Contains(r.Principals, PrincipalService) {
		return nil, errors.New("the service principal requires a public rule")
	}
	return segments, nil
}

// ValidChannel reports whether name is a legal channel name. The charset
// excludes '*' and braces, so a name can never be read as a pattern.
func ValidChannel(name string) bool {
	if len(name) > maxChannelLen {
		return false
	}
	segments := strings.Split(name, ":")
	if len(segments) > maxSegments {
		return false
	}
	return !slices.ContainsFunc(segments, func(s string) bool { return !validSegment(s) })
}

func validSegment(s string) bool {
	if s == "" || len(s) > maxSegmentLen {
		return false
	}
	for i := range len(s) {
		c := s[i]
		if !('a' <= c && c <= 'z' || 'A' <= c && c <= 'Z' || '0' <= c && c <= '9' || c == '_' || c == '.' || c == '-') {
			return false
		}
	}
	return true
}

// Allows reports whether principal may perform action on channel.
func (p Policy) Allows(principal Principal, channel string, action Action) bool {
	if !ValidChannel(channel) {
		return false
	}
	segments := strings.Split(channel, ":")
	return slices.ContainsFunc(p.rules, func(r compiledRule) bool {
		return slices.Contains(r.Actions, action) &&
			slices.Contains(r.Principals, principal.Kind) &&
			(len(r.Roles) == 0 || slices.Contains(r.Roles, principal.Role)) &&
			matchSegments(r.segments, segments, principal)
	})
}

// matchSegments compares segment by segment. No regular expression is built
// from user data, so an id cannot change what a pattern means.
func matchSegments(pattern, channel []string, principal Principal) bool {
	last := len(pattern) - 1
	if pattern[last] == starSegment {
		if len(channel) < len(pattern) {
			return false
		}
		channel = channel[:len(pattern)]
	} else if len(channel) != len(pattern) {
		return false
	}
	for i, want := range pattern {
		switch want {
		case starSegment:
		case uidSegment:
			// Owner rules admit users only (parseRule rejects the service
			// principal), so this is always a user's own id.
			if principal.UserID == "" || channel[i] != principal.UserID {
				return false
			}
		default:
			if channel[i] != want {
				return false
			}
		}
	}
	return true
}
