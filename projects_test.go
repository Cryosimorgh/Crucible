package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestProjectLibraryIsolation(t *testing.T) {
	f := filepath.Join(t.TempDir(), "state.json")
	old := NewServer(f)
	old.st.Topic = "Legacy"
	old.st.Nodes = []Node{{ID: "N0001", Title: "Preserved", Status: "complete"}}
	old.saveLocked()
	m, e := NewManager(f)
	if e != nil {
		t.Fatal(e)
	}
	h := m.handler()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest(method, path, strings.NewReader(body)))
		return w
	}
	create := func(name string) string {
		w := call("POST", "/api/projects", `{"name":"`+name+`","from":"legacy"}`)
		if w.Code != 200 {
			t.Fatal(w.Body.String())
		}
		var x map[string]string
		json.Unmarshal(w.Body.Bytes(), &x)
		return x["id"]
	}
	a, b := create("Alpha"), create("Beta")
	if a == b {
		t.Fatal("duplicate ID")
	}
	m.projects[a].st.Topic = "Only Alpha"
	m.projects[a].saveLocked()
	w := call("GET", "/p/"+b+"/api/state", "")
	if w.Code != http.StatusOK || strings.Contains(w.Body.String(), "Only Alpha") {
		t.Fatalf("isolation: %d %s", w.Code, w.Body.String())
	}
	if w = call("GET", "/p/"+a+"/", ""); w.Code != 200 || !strings.Contains(w.Body.String(), "Projects") {
		t.Fatal("workspace routing")
	}
	if w = call("GET", "/api/projects", ""); !strings.Contains(w.Body.String(), "Legacy") || !strings.Contains(w.Body.String(), "Alpha") {
		t.Fatal(w.Body.String())
	}
	m2, e := NewManager(f)
	if e != nil || len(m2.projects) != 3 || m2.projects[a].st.Topic != "Only Alpha" || m2.projects["legacy"].st.Nodes[0].Title != "Preserved" {
		t.Fatal("reload/migration failed")
	}
	if _, e = os.Stat(f); e != nil {
		t.Fatal(e)
	}
}
func TestExistingPlanCannotBeReset(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "test"
	s.st.Nodes = []Node{{ID: "N1"}}
	w := httptest.NewRecorder()
	s.handler().ServeHTTP(w, httptest.NewRequest("POST", "/api/start", strings.NewReader(`{"topic":"new topic"}`)))
	if w.Code != 409 || len(s.st.Nodes) != 1 {
		t.Fatal(w.Code, w.Body.String())
	}
}
