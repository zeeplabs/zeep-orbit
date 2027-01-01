package realtime

import (
	"strings"
	"testing"
)

const uidA, uidB = "11111111-1111-1111-1111-111111111111", "22222222-2222-2222-2222-222222222222"

func user(id, role string) Principal { return Principal{Kind: PrincipalUser, UserID: id, Role: role} }

var serviceCaller = Principal{Kind: PrincipalService}

func mustCompile(t *testing.T, rules ...Rule) Policy {
	t.Helper()
	p, err := CompileRules(rules)
	if err != nil {
		t.Fatalf("CompileRules: %v", err)
	}
	return p
}

func all() []Action { return []Action{ActionJoin, ActionPublish, ActionSubscribe} }

// RT-12: no rule means no, per action.
func TestPolicyDeniesByDefault(t *testing.T) {
	empty := mustCompile(t)
	for _, a := range all() {
		if empty.Allows(user(uidA, "member"), "lobby", a) {
			t.Errorf("empty policy allowed %s", a)
		}
	}
	joinOnly := mustCompile(t, Rule{Pattern: "lobby", Actions: []Action{ActionJoin}, Public: true})
	for a, want := range map[Action]bool{ActionJoin: true, ActionPublish: false, ActionSubscribe: false} {
		if got := joinOnly.Allows(user(uidA, "member"), "lobby", a); got != want {
			t.Errorf("join-only rule, %s = %v, want %v", a, got, want)
		}
	}
}

func TestPolicyMatching(t *testing.T) {
	policy := mustCompile(t,
		Rule{Pattern: "user:{uid}:*", Actions: all()},
		Rule{Pattern: "room:*:chat", Actions: all(), Public: true},
		Rule{Pattern: "ops:*", Actions: all(), Roles: []string{"admin"}},
		Rule{Pattern: "jobs:*", Actions: []Action{ActionPublish}, Public: true, Principals: []PrincipalKind{PrincipalService}},
	)
	for _, tc := range []struct {
		name    string
		p       Principal
		channel string
		want    bool
	}{
		// RT-13: {uid} is the caller's own id, nothing else.
		{"own channel", user(uidA, "member"), "user:" + uidA + ":desktop", true},
		{"own channel, deeper", user(uidA, "member"), "user:" + uidA + ":desktop:inbox", true},
		{"other user's channel", user(uidB, "member"), "user:" + uidA + ":desktop", false},
		{"trailing star needs a segment", user(uidA, "member"), "user:" + uidA, false},
		{"uid as prefix only", user(uidA, "member"), "user:" + uidA + "x:desktop", false},
		{"empty uid never matches", user("", "member"), "user::desktop", false},
		{"service never matches uid", Principal{Kind: PrincipalService, UserID: uidA}, "user:" + uidA + ":desktop", false},
		// A star in the middle is exactly one segment.
		{"middle star", user(uidA, "member"), "room:42:chat", true},
		{"middle star, two segments", user(uidA, "member"), "room:42:43:chat", false},
		{"middle star, none", user(uidA, "member"), "room:chat", false},
		// RT-14: role and principal restrictions.
		{"role allowed", user(uidA, "admin"), "ops:deploy", true},
		{"role denied", user(uidA, "member"), "ops:deploy", false},
		{"service has no role", serviceCaller, "ops:deploy", false},
		{"service rule, service", serviceCaller, "jobs:1", true},
		{"service rule, user", user(uidA, "member"), "jobs:1", false},
		{"default principal is user only", serviceCaller, "room:42:chat", false},
		// RT-15: public still needs an authenticated principal.
		{"zero principal", Principal{}, "room:42:chat", false},
	} {
		if got := policy.Allows(tc.p, tc.channel, ActionPublish); got != tc.want {
			t.Errorf("%s: Allows(%q) = %v, want %v", tc.name, tc.channel, got, tc.want)
		}
	}
}

// Channel names come from clients: a name must never act as a pattern.
func TestValidChannel(t *testing.T) {
	long := strings.Repeat("a", 64)
	for name, want := range map[string]bool{
		"lobby":                             true,
		"user:" + uidA + ":desk_1.2":        true,
		strings.Repeat("a:", 7) + "a":       true,
		long:                                true,
		"":                                  false,
		"a::b":                              false,
		":a":                                false,
		"a:":                                false,
		"user:*":                            false,
		"user:{uid}":                        false,
		"a b":                               false,
		"a/b":                               false,
		"a\nb":                              false,
		"café":                              false,
		long + "a":                          false,
		strings.Repeat("a:", 8) + "a":       false,
		strings.Repeat(long+":", 4) + "abc": false, // 263 chars
	} {
		if got := ValidChannel(name); got != want {
			t.Errorf("ValidChannel(%q) = %v, want %v", name, got, want)
		}
	}
	everything := mustCompile(t, Rule{Pattern: "*", Actions: all(), Public: true})
	if everything.Allows(user(uidA, "member"), "user:*", ActionJoin) {
		t.Error("an invalid channel name was allowed by a catch-all rule")
	}
}

// Every rule declares exactly one scope: owner, role or public.
func TestCompileRulesRejects(t *testing.T) {
	join := []Action{ActionJoin}
	for name, r := range map[string]Rule{
		"no scope":            {Pattern: "lobby", Actions: join},
		"owner and public":    {Pattern: "user:{uid}", Actions: join, Public: true},
		"owner and role":      {Pattern: "user:{uid}", Actions: join, Roles: []string{"admin"}},
		"role and public":     {Pattern: "lobby", Actions: join, Roles: []string{"admin"}, Public: true},
		"no actions":          {Pattern: "lobby", Public: true},
		"unknown action":      {Pattern: "lobby", Actions: []Action{"delete"}, Public: true},
		"unknown principal":   {Pattern: "lobby", Actions: join, Public: true, Principals: []PrincipalKind{"root"}},
		"empty role":          {Pattern: "lobby", Actions: join, Roles: []string{""}},
		"service with uid":    {Pattern: "user:{uid}", Actions: join, Principals: []PrincipalKind{PrincipalService}},
		"service with role":   {Pattern: "lobby", Actions: join, Roles: []string{"admin"}, Principals: []PrincipalKind{PrincipalService}},
		"empty pattern":       {Pattern: "", Actions: join, Public: true},
		"empty segment":       {Pattern: "a::b", Actions: join, Public: true},
		"partial star":        {Pattern: "room:a*", Actions: join, Public: true},
		"partial placeholder": {Pattern: "user:x{uid}", Actions: join},
		"unknown placeholder": {Pattern: "org:{org}", Actions: join, Public: true},
		"too many segments":   {Pattern: strings.Repeat("a:", 8) + "a", Actions: join, Public: true},
	} {
		if _, err := CompileRules([]Rule{r}); err == nil {
			t.Errorf("%s: rule %+v was accepted", name, r)
		}
	}
}
