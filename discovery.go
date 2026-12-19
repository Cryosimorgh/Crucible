package main

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/url"
	"os"
	"sort"
	"strings"
	"time"
)

func modelListURL(base, provider string) string {
	if provider == "ollama" {
		return strings.TrimSuffix(modelURL(base, provider), "/chat") + "/tags"
	}
	return strings.TrimSuffix(modelURL(base, provider), "/chat/completions") + "/models"
}

func environmentKey(base string) string {
	expected, e := localEndpoint(os.Getenv("CRUCIBLE_API_BASE"))
	if e != nil || expected != base {
		return ""
	}
	return strings.TrimSpace(os.Getenv("CRUCIBLE_API_KEY"))
}

func (s *Server) discover(w http.ResponseWriter, r *http.Request) {
	var x struct {
		Endpoint, Provider string
		Key                *string `json:"api_key"`
	}
	if decode(r, &x) != nil || (x.Provider != "openai" && x.Provider != "ollama") {
		http.Error(w, "Choose a provider", 400)
		return
	}
	base, e := localEndpoint(x.Endpoint)
	if e != nil {
		http.Error(w, e.Error(), 400)
		return
	}
	s.mu.Lock()
	key := environmentKey(base)
	if base == s.st.Endpoint && x.Provider == s.st.Provider {
		key = s.apiKey
	}
	s.mu.Unlock()
	if x.Key != nil {
		key = strings.TrimSpace(*x.Key)
	}
	ctx, cancel := context.WithTimeout(r.Context(), 10*time.Second)
	defer cancel()
	target := modelListURL(base, x.Provider)
	for attempt := 0; attempt < 2; attempt++ {
		req, err := http.NewRequestWithContext(ctx, "GET", target, nil)
		if err != nil {
			http.Error(w, "Invalid discovery URL", 400)
			return
		}
		if key != "" {
			req.Header.Set("Authorization", "Bearer "+key)
		}
		req.Header.Set("Accept", "application/json")
		res, err := s.client.Do(req)
		if err != nil {
			http.Error(w, "Model list unavailable. Check the URL or enter an ID manually.", 502)
			return
		}
		data, err := io.ReadAll(io.LimitReader(res.Body, 4<<20))
		res.Body.Close()
		if res.StatusCode == 401 || res.StatusCode == 403 {
			http.Error(w, "Model list access denied. Check your API key or enter a model ID manually.", res.StatusCode)
			return
		}
		if res.StatusCode == 404 && attempt == 0 && x.Provider == "openai" {
			u, _ := url.Parse(base)
			if u.Path == "" {
				target = base + "/models"
			} else if !strings.HasSuffix(base, "/v1") && !strings.HasSuffix(base, "/chat/completions") {
				target = base + "/v1/models"
			} else {
				break
			}
			continue
		}
		if err != nil || res.StatusCode != 200 {
			break
		}
		var obj struct {
			Data   []struct{ ID string }
			Models []struct{ Name, Model string }
		}
		if json.Unmarshal(data, &obj) != nil {
			break
		}
		ids := []string{}
		seen := map[string]bool{}
		add := func(id string) {
			id = strings.TrimSpace(id)
			if id != "" && len(id) <= 512 && !seen[id] && (key == "" || !strings.Contains(id, key)) {
				seen[id] = true
				ids = append(ids, id)
			}
		}
		for _, m := range obj.Data {
			add(m.ID)
		}
		for _, m := range obj.Models {
			if m.Name != "" {
				add(m.Name)
			} else {
				add(m.Model)
			}
		}
		sort.Strings(ids)
		w.Header().Set("Cache-Control", "no-store")
		writeJSON(w, ids)
		return
	}
	http.Error(w, "Provider did not return a model list. Manual model IDs still work.", 502)
}
