"""Exercise actual served HTML and backend APIs with a browser DOM.
Run against a disposable server: python tools_browser_test.py [base URL].
"""
import sys
from playwright.sync_api import sync_playwright
base=sys.argv[1] if len(sys.argv)>1 else 'http://127.0.0.1:18765'
with sync_playwright() as p:
    browser=p.chromium.launch(executable_path='/usr/bin/chromium',args=['--no-sandbox','--disable-dev-shm-usage'])
    page=browser.new_page(viewport={'width':1500,'height':900})
    errors=[]
    page.on('pageerror',lambda e:errors.append(str(e)))
    r=page.request.post(base+'/api/projects',data={'name':'UI regression'})
    assert r.ok,r.text()
    project=base+'/p/'+r.json()['id']+'/'
    def fetch(path,method,body):
        r=page.request.fetch(project+path,method=method,data=body,headers={'Content-Type':'application/json'})
        return {'status':r.status,'body':r.text()}
    page.expose_function('backendFetch',fetch)
    html=page.request.get(project+'tools').text()
    bridge="""<script>window.fetch=async (url,opt={})=>{const r=await backendFetch(String(url),opt.method||'GET',opt.body||null);return new Response(r.body,{status:r.status});}; history.replaceState=()=>{};</script>"""
    page.set_content(html.replace('<main>',bridge+'<main>',1))
    page.wait_for_function("document.getElementById('case').options.length>0 && document.getElementById('busy').textContent==='Ready'",timeout=10000)
    for panel in ['researchPanel','tracePanel','benchPanel','revPanel','metricsPanel','improvePanel','policyPanel']:
        page.locator(f'button[data-tab={panel}]').click()
        assert page.locator('#'+panel).is_visible(),panel
    assert page.locator('#trace').get_attribute('type')=='checkbox'
    assert page.locator('#runTrace').count()==1
    assert page.evaluate("()=>{let ids=[...document.querySelectorAll('[id]')].map(x=>x.id);return new Set(ids).size===ids.length}")
    page.locator('#research').check()
    page.locator('#policyForm button[type=submit]').click()
    page.wait_for_function("document.getElementById('researchStatus').textContent.startsWith('Online research enabled')",timeout=10000)
    assert not errors,errors
    browser.close()
print('PASS: served HTML, actual backend APIs, seven panels, unique IDs, benchmark initialization, policy save; no page errors')
