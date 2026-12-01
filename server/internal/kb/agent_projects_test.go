package kb

import (
	"errors"
	"testing"
)

func slugsOf(ps []*Project) []string {
	var out []string
	for _, p := range ps {
		out = append(out, p.Slug)
	}
	return out
}

// A session without a placement belongs to its directory's projects; a placed one to the projects it was placed in,
// in the timeline's answer and across a reload of the file; removing the placement puts the directory answer back.
func TestAgentPlacementReplacesTheDirectoryAnswer(t *testing.T) {
	e := testEngine(t, nil)
	for _, p := range []*Project{
		{Slug: "tools", Name: "Tools", Status: "active", Dirs: []string{"box:/code/work"}},
		{Slug: "refunds", Name: "Refund fixes", Status: "active", Aliases: []string{"refund status"}},
		{Slug: "old", Name: "Old", Status: "merged", MergedInto: "refunds"},
	} {
		if err := e.Store.PutProject(p); err != nil {
			t.Fatal(err)
		}
	}
	if got := slugsOf(e.ProjectsForAgent("box", "s1", "/code/work/sub")); len(got) != 1 || got[0] != "tools" {
		t.Fatalf("no placement: %v", got)
	}
	if _, err := e.PlaceAgent("box", "s1", []string{"nope"}); !errors.Is(err, ErrNotFound) {
		t.Fatalf("unknown project: %v", err)
	}
	// by name, by a merged project's slug and by alias: one project, once
	slugs, err := e.PlaceAgent("box", "s1", []string{"Refund fixes", "old", "refund status"})
	if err != nil || len(slugs) != 1 || slugs[0] != "refunds" {
		t.Fatalf("place: %v %v", slugs, err)
	}
	if got := slugsOf(e.ProjectsForAgent("box", "s1", "/code/work")); len(got) != 1 || got[0] != "refunds" {
		t.Fatalf("placed: %v", got)
	}
	if got := slugsOf(e.ProjectsForAgent("box", "s2", "/code/work")); len(got) != 1 || got[0] != "tools" {
		t.Fatalf("another session: %v", got)
	}
	if !e.HasAgentPlacements("refunds") || e.HasAgentPlacements("tools") {
		t.Fatal("HasAgentPlacements")
	}
	// a fresh store on the same directory reads the file
	st, err := NewStore(e.Store.Dir)
	if err != nil {
		t.Fatal(err)
	}
	e2 := &Engine{Store: st, Logf: func(string, ...any) {}}
	if l := e2.AgentPlacements(); len(l) != 1 || l[0].SessionID != "s1" || l[0].Projects[0] != "refunds" {
		t.Fatalf("reloaded: %+v", l)
	}
	if _, err := e.PlaceAgent("box", "s1", nil); err != nil {
		t.Fatal(err)
	}
	if got := slugsOf(e.ProjectsForAgent("box", "s1", "/code/work")); len(got) != 1 || got[0] != "tools" {
		t.Fatalf("removed: %v", got)
	}
	if m, s, ok := SplitAgentPlacementID(AgentPlacementID("box", "a~b")); !ok || m != "box" || s != "a~b" {
		t.Fatalf("id: %q %q %v", m, s, ok)
	}
}
