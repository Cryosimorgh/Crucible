//go:build browser

package main

import (
	"net/http/httptest"
	"os/exec"
	"path/filepath"
	"testing"
)

func TestClick(t *testing.T) {
	s := NewServer(filepath.Join(t.TempDir(), "state.json"))
	s.st.Model = "mock"
	s.st.Provider = "ollama"
	s.st.Endpoint = "http://127.0.0.1:1"
	c := challenge("snake", "move")
	for _, a := range []string{"A", "B", "C", "D"} {
		s.st.Major.Benchmarks = append(s.st.Major.Benchmarks, BenchmarkRun{Arm: a, Batch: "0123456789abcdef", Challenge: &c, Artifact: "test" + a, Status: "approval needed"})
	}
	s.st.Nodes = []Node{{ID: "N0001", Title: "Core", Status: "complete"}, {ID: "N0002", Parent: "N0001", Title: "Turn rules", Status: "approval"}, {ID: "N0003", Parent: "N0001", Title: "Food", Status: "complete"}}
	srv := httptest.NewServer(s.handler())
	defer srv.Close()
	out, e := exec.Command("python", "-c", `import os,sys,zipfile
from playwright.sync_api import sync_playwright
with sync_playwright() as p:
 b=p.chromium.launch(executable_path=os.getenv('CHROMIUM','/usr/bin/chromium'),args=['--no-sandbox'])
 page=b.new_page()
 page.on("pageerror",lambda e:print(e))
 page.goto(sys.argv[1]+'/tools#benchPanel')
 with page.expect_download(timeout=5000) as d:
  page.get_by_text('Export everything (.zip)').click(timeout=3500)
 z=zipfile.ZipFile(d.value.path())
 assert z.read('D.md')==b'testD' and len(z.namelist())==6
 page.set_default_timeout(6000)
 page.fill('#sharedPrompt','snake')
 for arm in 'ABCD': page.locator('input[name=trialArm][value='+arm+']').uncheck()
 assert page.locator('#compareAll').is_disabled()
 page.locator('input[name=trialArm][value=C]').check()
 page.click('#compareAll')
 page.locator('#trialResults article:only-child button[data-retry]').wait_for()
 assert 'C · Structured' in page.inner_text('#trialResults')
 page.locator('#trialResults button[data-retry]').click()
 page.get_by_text('Attempt 2').wait_for()
 page.click('#selectAllTrials')
 assert page.locator('input[name=trialArm]:checked').count()==4
 page.select_option('#batchPick','0123456789abcdef')
 assert page.locator('#trialResults article').count()==4
 page.goto(sys.argv[1]+'/graph')
 page.locator('.card').first.wait_for()
 assert page.locator('.card').count()==3
 page.click('#issues')
 assert page.locator('.card').count()==2
 page.fill('#search','food')
 page.click('#go')
 assert 'Food' in page.inner_text('#detail')
 page.click('.fold')
 assert page.locator('.card').count()==1
 page.route('**/api/models',lambda route:route.fulfill(json=['alpha','beta']))
 page.goto(sys.argv[1]+'/')
 page.wait_for_function("document.querySelector('#model').value==='mock'")
 if not page.locator('#settings').evaluate('(e)=>e.open'): page.locator('#settings summary').first.click()
 page.select_option('#modelPicker','beta',timeout=5000)
 assert page.input_value('#model')=='beta'
 page.goto(sys.argv[1]+'/resources')
 page.wait_for_selector('#save:enabled',timeout=5000)
 page.fill('#knowledge','Use regression tests')
 page.fill('#name','Quality')
 page.fill('#instructions','Review acceptance checks')
 page.click('#add')
 page.click('#save')
 page.get_by_text('Settings saved.').wait_for(timeout=4000)
 page.reload()
 page.wait_for_selector('#save:enabled')
 assert page.input_value('#knowledge')=='Use regression tests'
 assert 'Quality' in page.inner_text('#list')
 b.close()`, srv.URL).CombinedOutput()
	if e != nil {
		t.Fatal(string(out))
	}
}
