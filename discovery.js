let lookupTimer,seq=0,lookupController;
async function listModels(){
 const ticket=++seq,endpoint=el('endpoint').value.trim(),provider=el('provider').value;
 lookupController?.abort();lookupController=new AbortController();
 const pick=el('modelPicker'),status=el('modelStatus');
 pick.replaceChildren(new Option('Select a discovered model',''));pick.hidden=true;
 if(!endpoint)return;
 status.textContent='Loading models…';
 try{
 const resp=await fetch('api/models',{method:'POST',headers:{'Content-Type':'application/json'},signal:lookupController.signal,body:JSON.stringify({endpoint,provider,...(keyChanged?{api_key:el('key').value}:{})})});
 if(!resp.ok)throw Error(await resp.text());
 let ids=await resp.json();if(seq!==ticket)return;
 for(let id of ids)pick.add(new Option(id,id));
 pick.hidden=!ids.length;
 if(ids.includes(el('model').value))pick.value=el('model').value;
 if(ids.length===1&&!el('model').value){el('model').value=pick.value=ids[0];dirty=true}
 status.textContent=ids.length?ids.length+' models available. You can also enter an ID.':'No models listed. Enter an ID manually.';
 }catch(e){if(ticket===seq)status.textContent=e.message}
}
function scheduleLookup(){seq++;lookupController?.abort();clearTimeout(lookupTimer);el('modelPicker').hidden=true;lookupTimer=setTimeout(listModels,650)}
for(const id of ['endpoint','provider'])el(id).addEventListener('input',()=>{el('key').value='';keyChanged=false;el('model').value='';scheduleLookup()});
el('key').addEventListener('input',scheduleLookup);
el('modelPicker').onchange=()=>{if(el('modelPicker').value){el('model').value=el('modelPicker').value;dirty=true}};
el('reloadModels').onclick=()=>{clearTimeout(lookupTimer);listModels()};
el('settings').ontoggle=()=>{if(el('settings').open)scheduleLookup()};
