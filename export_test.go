package main

import (
	"archive/zip"
	"bytes"
	"io"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestExportComparison(t *testing.T) {
	s := &Server{}
	id := "0123456789abcdef"
	c := challenge("snake", "move")
	s.st.Major.Benchmarks = []BenchmarkRun{{Batch: "other", Artifact: "unrelated"}}
	for _, arm := range []string{"A", "B", "C", "D"} {
		b := BenchmarkRun{Batch: id, Challenge: &c, Arm: arm, Artifact: strings.Repeat("蛇", 10000) + arm}
		if arm == "C" {
			b.JudgeError = "missing quote"
		}
		if arm == "D" {
			b.Status = "approval needed"
		}
		s.st.Major.Benchmarks = append(s.st.Major.Benchmarks, b)
	}
	h := s.handler()
	for query, code := range map[string]int{"": 400, "0000000000000000": 404, id: 200} {
		w := httptest.NewRecorder()
		h.ServeHTTP(w, httptest.NewRequest("GET", "/api/benchmark/export?batch="+query, nil))
		if w.Code != code {
			t.Fatal(w.Code, query)
		}
		if code != 200 {
			continue
		}
		z, e := zip.NewReader(bytes.NewReader(w.Body.Bytes()), int64(w.Body.Len()))
		if e != nil {
			t.Fatal(e)
		}
		if len(z.File) != 6 {
			t.Fatal(len(z.File))
		}
		for _, f := range z.File {
			r, e := f.Open()
			if e != nil {
				t.Fatal(e)
			}
			data, e := io.ReadAll(r)
			r.Close()
			if e != nil || bytes.Contains(data, []byte("unrelated")) {
				t.Fatal(f.Name)
			}
			if len(f.Name) == 4 {
				if string(data) != strings.Repeat("蛇", 10000)+f.Name[:1] {
					t.Fatal(f.Name)
				}
			} else {
				for _, v := range []string{"approval needed", "missing quote", "snake"} {
					if !bytes.Contains(data, []byte(v)) {
						t.Fatal(f.Name, v)
					}
				}
			}
		}
	}
}
