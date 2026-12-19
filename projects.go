package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"sync/atomic"
)

type ProjectManager struct {
	store    *Store
	policy   *atomic.Pointer[PlanningPolicy]
	mu       sync.Mutex
	root     string
	projects map[string]*Server
}
type ProjectCard struct {
	ID      string `json:"id"`
	Name    string `json:"name"`
	Topic   string `json:"topic"`
	Model   string `json:"model"`
	Running bool   `json:"running"`
	Nodes   int    `json:"nodes"`
	Done    int    `json:"done"`
	Pending int    `json:"pending"`
	Blocked int    `json:"blocked"`
}

func validID(id string) bool {
	if len(id) != 32 {
		return false
	}
	_, e := hex.DecodeString(id)
	return e == nil
}
func NewManager(legacy string) (*ProjectManager, error) {
	m := &ProjectManager{root: legacy + ".projects", projects: map[string]*Server{}}
	if e := os.MkdirAll(m.root, 0700); e != nil {
		return nil, e
	}
	entries, e := os.ReadDir(m.root)
	if e != nil {
		return nil, e
	}
	for _, v := range entries {
		if !v.IsDir() || !validID(v.Name()) {
			continue
		}
		f := filepath.Join(m.root, v.Name(), "state.json")
		if b, e := os.ReadFile(f); e == nil {
			var st State
			if json.Unmarshal(b, &st) == nil {
				m.projects[v.Name()] = NewServer(f)
			}
		}
	}
	// Keep the legacy file in place, so old plans are never overwritten by migration.
	if b, e := os.ReadFile(legacy); e == nil {
		var st State
		if json.Unmarshal(b, &st) == nil && (st.Topic != "" || len(st.Nodes) > 0) {
			m.projects["legacy"] = NewServer(legacy)
		}
	}
	m.store = openStore(filepath.Join(m.root, "resources"))
	for _, s := range m.projects {
		s.store = m.store
	}
	m.initGlobalPolicy()
	return m, nil
}
func (m *ProjectManager) handler() http.Handler {
	mux := http.NewServeMux()
	m.policyRoutes(mux)
	mux.HandleFunc("GET /{$}", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		fmt.Fprint(w, libraryPage)
	})
	mux.HandleFunc("GET /api/projects", func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		cards := []ProjectCard{}
		for id, s := range m.projects {
			s.mu.Lock()
			c := ProjectCard{ID: id, Name: s.st.Name, Topic: s.st.Topic, Model: s.st.Model, Running: s.st.Running || s.worker, Nodes: len(s.st.Nodes)}
			if c.Name == "" {
				c.Name = c.Topic
			}
			if c.Name == "" {
				c.Name = "Untitled project"
			}
			for _, n := range s.st.Nodes {
				switch n.Status {
				case "complete":
					c.Done++
				case "approval":
					c.Pending++
				case "blocked":
					c.Blocked++
				}
			}
			s.mu.Unlock()
			cards = append(cards, c)
		}
		sort.Slice(cards, func(i, j int) bool {
			if cards[i].Name == cards[j].Name {
				return cards[i].ID < cards[j].ID
			}
			return cards[i].Name < cards[j].Name
		})
		writeJSON(w, cards)
	})
	mux.HandleFunc("POST /api/projects", func(w http.ResponseWriter, r *http.Request) {
		var x struct {
			Name string `json:"name"`
			From string `json:"from"`
		}
		if decode(r, &x) != nil || strings.TrimSpace(x.Name) == "" || len(x.Name) > 150 {
			http.Error(w, "Enter a project name (1–150 characters)", 400)
			return
		}
		m.mu.Lock()
		defer m.mu.Unlock()
		var raw [16]byte
		if _, e := rand.Read(raw[:]); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		id := hex.EncodeToString(raw[:])
		s := NewServer(filepath.Join(m.root, id, "state.json"))
		s.store = m.store
		s.globalPolicy = m.policy
		s.syncPolicyLocked()
		s.st.Name = strings.TrimSpace(x.Name)
		if old := m.projects[x.From]; old != nil {
			old.mu.Lock()
			s.st.Endpoint = old.st.Endpoint
			s.st.Provider = old.st.Provider
			s.st.Model = old.st.Model
			s.st.Mode = old.st.Mode
			s.st.Threshold = old.st.Threshold
			if old.st.Major.Policy != nil {
				p := *old.st.Major.Policy
				s.st.Major.Policy = &p
			}
			s.apiKey = old.apiKey
			s.st.HasKey = s.apiKey != ""
			old.mu.Unlock()
		}
		if e := s.persistLocked(); e != nil {
			http.Error(w, e.Error(), 500)
			return
		}
		m.projects[id] = s
		writeJSON(w, map[string]string{"id": id})
	})
	mux.HandleFunc("/p/{id}/{rest...}", func(w http.ResponseWriter, r *http.Request) {
		id := r.PathValue("id")
		m.mu.Lock()
		s := m.projects[id]
		m.mu.Unlock()
		if s == nil {
			http.NotFound(w, r)
			return
		}
		http.StripPrefix("/p/"+id, s.handler()).ServeHTTP(w, r)
	})
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Header.Get("Sec-Fetch-Site") == "cross-site" {
			http.Error(w, "Cross-site request denied", 403)
			return
		}
		if origin := r.Header.Get("Origin"); origin != "" && origin != "http://"+r.Host && origin != "https://"+r.Host {
			http.Error(w, "Origin mismatch", 403)
			return
		}
		mux.ServeHTTP(w, r)
	})
}
