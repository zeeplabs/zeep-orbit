package realtime

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func connIDs(members []Member) string {
	ids := make([]string, len(members))
	for i, m := range members {
		ids[i] = m.ConnectionID
	}
	return strings.Join(ids, ",")
}

// RT-26, RT-27: join returns the snapshot, leave removes exactly one member.
func TestMemoryPresence(t *testing.T) {
	ctx := context.Background()
	p := NewMemoryPresence()

	state := json.RawMessage(`{"n":1}`)
	if _, err := p.Join(ctx, "app1", "lobby", Member{ConnectionID: "b", UserID: "u", State: state}); err != nil {
		t.Fatal(err)
	}
	state[5] = '9' // the store must not alias the caller's buffer
	snapshot, err := p.Join(ctx, "app1", "lobby", Member{ConnectionID: "a", UserID: "u"})
	if err != nil || connIDs(snapshot) != "a,b" || string(snapshot[1].State) != `{"n":1}` {
		t.Fatalf("snapshot %v err %v", snapshot, err)
	}

	if other, _ := p.List(ctx, "app2", "lobby"); len(other) != 0 {
		t.Fatalf("app2 sees %v", other)
	}

	if m, ok, _ := p.Update(ctx, "app1", "lobby", "a", json.RawMessage(`{"n":2}`)); !ok || string(m.State) != `{"n":2}` {
		t.Fatalf("update: %v %v", m, ok)
	}
	if _, ok, _ := p.Update(ctx, "app1", "lobby", "ghost", nil); ok {
		t.Fatal("updated a member that is not there")
	}

	if m, ok, _ := p.Leave(ctx, "app1", "lobby", "a"); !ok || m.ConnectionID != "a" {
		t.Fatalf("leave: %v %v", m, ok)
	}
	if _, ok, _ := p.Leave(ctx, "app1", "lobby", "a"); ok {
		t.Fatal("left twice")
	}
	if rest, _ := p.List(ctx, "app1", "lobby"); connIDs(rest) != "b" {
		t.Fatalf("rest = %v", rest)
	}
}

// RT-29.
func TestValidState(t *testing.T) {
	for state, want := range map[string]bool{
		``: true, `{}`: true, `{"a":1}`: true,
		`[1]`: false, `"x"`: false, `null`: false, `{`: false,
		`{"a":"` + strings.Repeat("x", 40) + `"}`: false,
	} {
		if got := ValidState(json.RawMessage(state), 32); got != want {
			t.Errorf("ValidState(%s) = %v, want %v", state, got, want)
		}
	}
}
