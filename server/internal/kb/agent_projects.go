package kb

import (
	"errors"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nwverse/persona/server/internal/kbwire"
	"github.com/nwverse/persona/server/internal/wireids"
)

// Agent placements: which projects one Agent session works for, said by something that knows better than the
// session's directory does (an extension, through PUT /api/v1/kb/agent-projects/<machine>~<session>).
//
// The default stays what it was: an Agent belongs to the projects whose code directories hold its working directory
// (ProjectsForDir). That cannot tell sessions apart when every one of them runs in the same directory. A placement
// names the projects for one session and replaces the directory answer for it, in the project's timeline (the line
// each finished turn adds) and in the project's list of Agents. A session without a placement, or whose placed
// projects are all gone, gets the directory answer as before.
//
// The placements are one file, projects/.agent-projects.json (a dot file, so listings and search skip it), kept to
// the newest agentPlacementsMost.

// KindAgentProjects is the kind the placements are read and written under in the knowledge base's routes.
const KindAgentProjects = "agent-projects"

// agentPlacementsMost bounds the file: the oldest placements go first.
const agentPlacementsMost = 5000

type agentPlacements struct {
	mu     sync.Mutex
	loaded bool
	byKey  map[string]kbwire.AgentPlacement
}

func (s *Store) agentPlacementsPath() string {
	return filepath.Join(s.Dir, KindProject, ".agent-projects.json")
}

func agentPlacementKey(machine, session string) string { return machine + "~" + session }

// AgentPlacementID is the id a session's placement goes by in the routes ("<machine>~<session>").
func AgentPlacementID(machine, session string) string { return agentPlacementKey(machine, session) }

// SplitAgentPlacementID is the machine and session of a placement id; false when it names neither.
func SplitAgentPlacementID(id string) (machine, session string, ok bool) {
	machine, session, ok = strings.Cut(id, "~")
	machine, session = strings.TrimSpace(machine), strings.TrimSpace(session)
	return machine, session, ok && machine != "" && session != ""
}

// placements returns s's placements, read from the file the first time (the store keeps them in memory). The caller
// must not hold its mutex.
func (s *Store) placements() *agentPlacements {
	ap := &s.agentPlaced
	ap.mu.Lock()
	defer ap.mu.Unlock()
	if !ap.loaded {
		var list []kbwire.AgentPlacement
		_, _ = readJSON(s.agentPlacementsPath(), &list)
		ap.byKey = make(map[string]kbwire.AgentPlacement, len(list))
		for _, p := range list {
			if p.MachineID != "" && p.SessionID != "" && len(p.Projects) > 0 {
				ap.byKey[agentPlacementKey(string(p.MachineID), string(p.SessionID))] = p
			}
		}
		ap.loaded = true
	}
	return ap
}

// AgentPlacements lists the placements, newest first.
func (e *Engine) AgentPlacements() []kbwire.AgentPlacement {
	ap := e.Store.placements()
	ap.mu.Lock()
	out := make([]kbwire.AgentPlacement, 0, len(ap.byKey))
	for _, p := range ap.byKey {
		out = append(out, p)
	}
	ap.mu.Unlock()
	sort.Slice(out, func(i, j int) bool {
		if !out[i].Updated.Equal(out[j].Updated) {
			return out[i].Updated.After(out[j].Updated)
		}
		return agentPlacementKey(string(out[i].MachineID), string(out[i].SessionID)) < agentPlacementKey(string(out[j].MachineID), string(out[j].SessionID))
	})
	return out
}

// AgentPlacement is the placement of one session, if it has one.
func (e *Engine) AgentPlacement(machine, session string) (kbwire.AgentPlacement, bool) {
	if machine == "" || session == "" {
		return kbwire.AgentPlacement{}, false
	}
	ap := e.Store.placements()
	ap.mu.Lock()
	defer ap.mu.Unlock()
	p, ok := ap.byKey[agentPlacementKey(machine, session)]
	return p, ok
}

// HasAgentPlacements says whether any session is placed in project slug.
func (e *Engine) HasAgentPlacements(slug string) bool {
	ap := e.Store.placements()
	ap.mu.Lock()
	defer ap.mu.Unlock()
	for _, p := range ap.byKey {
		if slices.Contains(p.Projects, slug) {
			return true
		}
	}
	return false
}

// PlaceAgent says which projects (slugs, names or aliases) the session works for; none removes its placement, which
// puts it back under the projects of its directory. A project that does not exist is an error and changes nothing.
// A merged project stands for the one it was merged into. Returns the slugs kept.
func (e *Engine) PlaceAgent(machine, session string, projects []string) ([]string, error) {
	if machine == "" || session == "" {
		return nil, errors.New("agent placement: machine and session are required")
	}
	if e.Store.ReadOnly() {
		return nil, errors.New("knowledge base is read-only")
	}
	var slugs []string
	for _, ref := range projects {
		ref = strings.TrimSpace(ref)
		if ref == "" {
			continue
		}
		p, ok := e.placedProject(ref)
		if !ok {
			return nil, ErrNotFound
		}
		if !slices.Contains(slugs, p.Slug) {
			slugs = append(slugs, p.Slug)
		}
	}
	ap := e.Store.placements()
	ap.mu.Lock()
	defer ap.mu.Unlock()
	key := agentPlacementKey(machine, session)
	if len(slugs) == 0 {
		if _, ok := ap.byKey[key]; !ok {
			return nil, nil
		}
		delete(ap.byKey, key)
	} else {
		ap.byKey[key] = kbwire.AgentPlacement{MachineID: wireids.MachineID(machine), SessionID: wireids.SessionID(session), Projects: slugs, Updated: time.Now().UTC()}
	}
	list := make([]kbwire.AgentPlacement, 0, len(ap.byKey))
	for _, p := range ap.byKey {
		list = append(list, p)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Updated.After(list[j].Updated) })
	for len(list) > agentPlacementsMost {
		last := list[len(list)-1]
		delete(ap.byKey, agentPlacementKey(string(last.MachineID), string(last.SessionID)))
		list = list[:len(list)-1]
	}
	if err := writeJSON(e.Store.agentPlacementsPath(), list); err != nil {
		return nil, err
	}
	return slugs, nil
}

// placedProject finds the live project ref names: its slug, else its name or an alias; a merged one leads to the
// project it was merged into.
func (e *Engine) placedProject(ref string) (*Project, bool) {
	p, ok := e.Store.Project(ref)
	if !ok {
		n := normName(ref)
		for _, c := range e.Store.Projects() {
			if c.Live() && (normName(c.Name) == n || hasAlias(c, n)) {
				p, ok = c, true
				break
			}
		}
	}
	for i := 0; ok && !p.Live() && p.MergedInto != "" && i < 8; i++ {
		p, ok = e.Store.Project(p.MergedInto)
	}
	if !ok || !p.Live() {
		return nil, false
	}
	return p, true
}

// ProjectsForAgent returns the projects the session on machine working in dir belongs to: the ones it was placed in
// (PlaceAgent) when any of them still exists, else the projects whose code directories hold dir (ProjectsForDir).
func (e *Engine) ProjectsForAgent(machine, session, dir string) []*Project {
	if pl, ok := e.AgentPlacement(machine, session); ok {
		var out []*Project
		for _, slug := range pl.Projects {
			if p, ok := e.placedProject(slug); ok && !slices.ContainsFunc(out, func(o *Project) bool { return o.Slug == p.Slug }) {
				out = append(out, p)
			}
		}
		if len(out) > 0 {
			return out
		}
	}
	return e.ProjectsForDir(machine, dir)
}
