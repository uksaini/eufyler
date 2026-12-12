import {animate,enter,fitHeight,openModal,closeModal,reducedMotion} from './motion.js';
import {ScanOverview} from './scan.js';
const $ = (selector, root = document) => root.querySelector(selector);
const $$ = (selector, root = document) => [...root.querySelectorAll(selector)];
const escapeHTML = value => String(value ?? '').replace(/[&<>"']/g, c => ({'&':'&amp;','<':'&lt;','>':'&gt;','"':'&quot;',"'":'&#39;'}[c]));
const paths = {
  drive:'M4 4h16v16H4zM4 14h16M7 17h.01M17 17h.01', up:'m6 12 6-6 6 6M12 6v14', refresh:'M20 7v5h-5M4 17v-5h5M6 7a7 7 0 0 1 12-1l2 6M4 12l2 6a7 7 0 0 0 12-1', file:'M5 3h9l5 5v13H5zM14 3v6h5',
  folder:'M3 7V5a1 1 0 0 1 1-1h5l2 3h9a1 1 0 0 1 1 1v11a1 1 0 0 1-1 1H4a1 1 0 0 1-1-1V7Z',
  arrow:'m9 5 7 7-7 7', download:'M12 3v12m-5-5 5 5 5-5M4 16v4h16v-4',
  check:'m5 12 4 4L19 6', close:'m6 6 12 12M6 18 18 6', more:'M5 12h.01M12 12h.01M19 12h.01',
  lock:'M6 10h12v11H6zM8 10V6a4 4 0 0 1 8 0v4', film:'M4 3h16v18H4zM8 3v18M16 3v18M4 8h4M4 16h4M16 8h4M16 16h4',
  play:'m9 5 11 7-11 7Z', pause:'M8 5v14M16 5v14', volume:'M4 9h4l5-4v14l-5-4H4zM17 8a6 6 0 0 1 0 8M20 5a10 10 0 0 1 0 14',
  mute:'M4 9h4l5-4v14l-5-4H4zM17 9l5 6M17 15l5-6', full:'M8 3H3v5M16 3h5v5M3 16v5h5M21 16v5h-5',
  back:'M4 8V3m0 5h5M4 8a9 9 0 1 1-1 9', forward:'M20 8V3m0 5h-5M20 8a9 9 0 1 0 1 9',
  power:'M12 2v10M6 5a9 9 0 1 0 12 0', shield:'m12 3 8 3v6c0 5-8 9-8 9s-8-4-8-9V6z', clock:'M12 7v5l3 2M21 12a9 9 0 1 1-18 0 9 9 0 0 1 18 0'
};
const icon = name => `<svg viewBox="0 0 24 24" aria-hidden="true"><path d="${paths[name] || paths.film}"/></svg>`;
const timeZone = Intl.DateTimeFormat().resolvedOptions().timeZone;
const dateLabel = ms => new Date(ms).toLocaleDateString(undefined, {day:'numeric',month:'long',year:'numeric'});
const clockLabel = ms => new Date(ms).toLocaleTimeString('en-GB', {hour:'2-digit',minute:'2-digit',second:'2-digit',hour12:false});
const shortClock = ms => clockLabel(ms).slice(0,5);
const dayKey = ms => { const d=new Date(ms);return `${d.getFullYear()}-${String(d.getMonth()+1).padStart(2,'0')}-${String(d.getDate()).padStart(2,'0')}`; };
const localInput = ms => `${dayKey(ms)}T${clockLabel(ms)}`;
const parseInput = value => new Date(value).getTime();
const durationLabel = ms => {let sec=Math.max(0,Math.round(ms/1000));const h=Math.floor(sec/3600),m=Math.floor(sec%3600/60),s=sec%60;return [h?`${h}h`:'',m?`${m}m`:'',s||!h&&!m?`${s}s`:''].filter(Boolean).join(' ');};
const bytesLabel = bytes => bytes >= 1e9 ? `${(bytes/1e9).toFixed(1)} GB` : `${(bytes/1e6).toFixed(0)} MB`;

let state = null, renderedPhase = '', library = null, serialValue = '', refreshing = false, selectedDay = '', zoom = 'day', currentMs = 0, playback = null, playbackGeneration = 0, controller = null, objectURL = null, mediaSource = null, sourceBuffer = null, nextSegment = 0, pumping = false, desiredPlaying = false, pumpTimer = null, lastShownSegment = -1;
let scanView=null, introResizeStop=null, modalResizeStop=null;
let selectionStart = null, selectionEnd = null, selectionDragging = false;
let currentExport = null, exportPlan = null, planTimer = null, planGeneration = 0, exportPoll = null, toastTimer = null, quitting = false;

async function api(path, data, signal) {
  const response = await fetch(path, {method: data === undefined ? 'GET':'POST',headers:data===undefined?{}:{'Content-Type':'application/json'},body:data===undefined?undefined:JSON.stringify(data),signal});
  const type=response.headers.get('content-type')||'';
  const value=type.includes('json')?await response.json():{error:await response.text()};
  if(!response.ok) throw new Error(value.error||'The request could not be completed.');
  return value;
}
function toast(message){clearTimeout(toastTimer);$('#toast').textContent=message;$('#toast').classList.add('visible');toastTimer=setTimeout(()=>$('#toast').classList.remove('visible'),6500);}
function header(){return `<header class="topbar"><div class="brand"><img src="/icon.svg" alt=""><span>Eufyler</span></div><div class="top-right"><span class="local-indicator"><i class="dot"></i>Fully local</span><details class="menu"><summary aria-label="App menu">${icon('more')}</summary><div class="menu-panel"><button id="menu-card">${icon('folder')}Change card</button><button id="menu-quit">${icon('power')}Quit Eufyler</button></div></details></div></header>`;}
function bindHeader(){ $('#menu-card').onclick=selectFolder;$('#menu-quit').onclick=async()=>{quitting=true;if(sourcePicker)closeSourcePicker(sourcePicker);disposeIntro();modalResizeStop?.();stopPlayback();if(exportPoll)clearInterval(exportPoll);await api('/api/quit',{}).catch(()=>{});$('#app').innerHTML=`<main class="quit-screen"><img src="/icon.svg" width="48" height="48" alt="" style="margin:auto"><h1>Eufyler stopped.</h1><p>You can close this tab.</p></main>`;}; }
function steps(active){return `<div class="stepper">${['Choose card','Unlock','View & export'].map((label,i)=>`${i?'<i class="step-line"></i>':''}<div class="step ${i===active?'active':i<active?'done':''}"><span>${i<active?'✓':String(i+1).padStart(2,'0')}</span>${label}</div>`).join('')}</div>`;}
function mergedIntervals(intervals){const result=[];for(const i of [...intervals].sort((a,b)=>a.start-b.start)){const last=result.at(-1);if(last&&i.start<=last.end)last.end=Math.max(last.end,i.end);else result.push({start:i.start,end:i.end});}return result;}
function dateCoverage(intervals){
  const days=new Map();
  for(const interval of mergedIntervals(intervals)){let cursor=interval.start;while(cursor<interval.end){const key=dayKey(cursor),date=new Date(key+'T00:00:00'),start=date.getTime();date.setDate(date.getDate()+1);const end=date.getTime(),until=Math.min(end,interval.end);if(!days.has(key))days.set(key,{key,start,end,duration:0,intervals:[]});const day=days.get(key);day.duration+=until-cursor;day.intervals.push({start:cursor,end:until});cursor=until;}}
  return [...days.values()];
}
function disposeIntro(){scanView?.destroy();scanView=null;introResizeStop?.();introResizeStop=null;}
function updateOverview(){
  if(!scanView)return;
  const intervals=library?.intervals||state.scan?.intervals||[],days=dateCoverage(intervals),count=library?.recordings.length||state.scan?.verified||0,bytes=library?.bytes||state.scan?.bytes||0,scanning=state.phase==='scanning';
  const total=days.reduce((sum,d)=>sum+d.duration,0);
  const activeStart=state.scan?.activeStart??intervals.at(-1)?.start;
  const activeKey=scanning&&activeStart?dayKey(activeStart):null;
  if(activeKey&&!days.some(d=>d.key===activeKey)){const start=new Date(activeKey+'T00:00:00').getTime(),end=new Date(activeKey+'T00:00:00');end.setDate(end.getDate()+1);days.push({key:activeKey,start,end:end.getTime(),duration:0});days.sort((a,b)=>a.start-b.start);}
  const shown=days.filter(d=>!activeKey||d.key<=activeKey);
  scanView.update({phase:state.phase,scanning,discovering:state.scan?.discovering,activeKey,count,timeZone,totalLabel:count?durationLabel(total):'—',summary:count?`${count} files · ${bytesLabel(bytes)} · ${days.length} ${days.length===1?'day':'days'}`:'Available footage',warning:library?.warnings.length?`${library.warnings.length} unreadable or unsupported files skipped.`:'',days:shown.map(d=>({key:d.key,label:dateLabel(d.start),durationLabel:durationLabel(d.duration),percent:Math.min(100,d.duration/(d.end-d.start)*100)}))});
}
function updateSteps(active){$$('.step').forEach((step,i)=>{step.classList.toggle('active',i===active);step.classList.toggle('done',i<active);$('span',step).textContent=i<active?'✓':String(i+1).padStart(2,'0');});}
function renderIntro(previousPhase=''){
  const phase=state.phase,locked=phase==='locked'||phase==='unlocking',scanning=phase==='scanning';
  let copy='';
  if(scanning){copy=`<div class="eyebrow">VERIFYING FILES</div><h1>Checking<br>recordings</h1><p>Reading the recording dates, checking the files, and building your timeline.</p><div class="scan-status"><i class="spin dark"></i><span id="scan-count">${state.scanCount} recordings checked</span></div><div id="scan-name" class="scanning-detail">${escapeHTML(state.scanName)}</div>`;}
  else if(locked){copy=`<div class="eyebrow">CARD VERIFIED</div><h1>Unlock<br>recordings</h1><p>Enter the serial number of the camera that made these recordings.</p><form id="unlock-form" class="intro-actions"><label class="field"><span>Camera serial number</span><input class="serial-input" id="serial" type="text" inputmode="text" autocomplete="off" spellcheck="false" maxlength="16" minlength="16" placeholder="16-character serial" value="${escapeHTML(serialValue)}" required ${phase==='unlocking'?'disabled':''}><small>Find the 16-character number on the camera label or in the camera app’s device information.</small></label><div class="error-message" id="intro-error" role="alert">${escapeHTML(state.error)}</div><button class="btn btn-primary" ${phase==='unlocking'?'disabled':''}>${phase==='unlocking'?'<i class="spin"></i>Unlocking recordings':icon('lock')+'Unlock recordings'}</button></form><button id="different-folder" class="text-button quiet-link">Choose a different folder</button>`;}
  else{copy=`<div class="eyebrow">SD CARD VIEWER</div><h1>Choose<br>your card</h1><p>Select the SD card or a copy of its contents to check the available footage.</p><div class="intro-actions"><button id="choose-folder" class="btn btn-primary">${icon('folder')}Browse cards & folders ${icon('arrow')}</button><p class="below-button">Select the whole SD card or a copied recordings folder.</p><div id="intro-error" class="error-message" role="alert">${escapeHTML(state.error)}</div></div>`;}
  const existing=$('.intro-shell'),sameUnlock=existing&&locked&&$('#unlock-form');
  if(!existing){
    disposeIntro();
    $('#app').innerHTML=header()+`<main class="intro-shell">${steps(locked?1:0)}<div class="intro-grid"><section class="intro-copy"><div class="intro-copy-inner"></div></section><section class="scan-overview" id="scan-overview" aria-label="Recordings by date"></section></div><footer class="intro-bottom"><span>${icon('shield')}Fully local</span><span>Source files are opened read-only.</span></footer></main>`;
    scanView=new ScanOverview($('#scan-overview'));
    introResizeStop=fitHeight($('.intro-copy'),$('.intro-copy-inner'));
  }
  updateSteps(locked?1:0);updateOverview();
  let appearance=null;
  if(sameUnlock){
    $('#serial').disabled=phase==='unlocking';const button=$('#unlock-form button');button.disabled=phase==='unlocking';button.innerHTML=phase==='unlocking'?'<i class="spin"></i>Unlocking recordings':icon('lock')+'Unlock recordings';$('#intro-error').textContent=state.error;
  }else{
    const inner=$('.intro-copy-inner');inner.getAnimations().forEach(a=>a.cancel());inner.innerHTML=copy;
    if(locked&&existing){
      const mobile=matchMedia('(max-width:720px)').matches;
      const distance=mobile?90:$('#scan-overview').getBoundingClientRect().left-$('.intro-copy').getBoundingClientRect().left;
      appearance=animate(inner,[{opacity:0,transform:mobile?`translateY(${distance}px)`:`translateX(${distance}px)`,clipPath:'inset(0 0 0 100%)'},{opacity:1,transform:'translate(0,0)',clipPath:'inset(0 0 0 0)'}],{duration:680});
    }else appearance=enter(inner,{duration:420});
  }
  bindHeader();if($('#choose-folder'))$('#choose-folder').onclick=selectFolder;if($('#different-folder'))$('#different-folder').onclick=selectFolder;
  if($('#unlock-form'))$('#unlock-form').onsubmit=async e=>{e.preventDefault();serialValue=$('#serial').value.trim().toUpperCase();try{await api('/api/unlock',{serial:serialValue});await refresh();}catch(error){$('#intro-error').textContent=error.message;}};
  if(phase==='locked'){const focus=()=>{if(state.phase==='locked')$('#serial')?.focus({preventScroll:true});};if(appearance)appearance.finished.then(focus,focus);else focus();}
}
let sourcePicker=null;
function selectFolder(){
  if(sourcePicker?.dialog.open)return;
  $('.menu')?.removeAttribute('open');
  const dialog=document.createElement('dialog');dialog.className='modal source-picker';dialog.id='source-picker';dialog.setAttribute('aria-labelledby','source-picker-title');
  dialog.innerHTML=`<div class="picker-heading"><div><div class="eyebrow">RECORDING SOURCE</div><h2 id="source-picker-title">Cards & folders</h2></div><div class="picker-heading-actions"><button class="icon-button" id="picker-refresh" aria-label="Refresh connected drives" title="Refresh connected drives">${icon('refresh')}</button><button class="icon-button" id="picker-close" aria-label="Close folder browser">${icon('close')}</button></div></div><div class="picker-layout"><aside class="picker-sidebar"><nav id="picker-locations" aria-label="Drives and folders"><div class="picker-loading"><i class="spin dark"></i>Finding drives…</div></nav><p id="picker-discovery-note" class="picker-discovery-note" role="status"></p></aside><section class="picker-main"><form id="picker-path-form" class="picker-pathbar"><button type="button" class="icon-button" id="picker-back" aria-label="Previous folder" disabled>${icon('arrow')}</button><button type="button" class="icon-button" id="picker-up" aria-label="Parent folder" disabled>${icon('up')}</button><input id="picker-path" aria-label="Folder path" placeholder="Enter a folder path" autocomplete="off" spellcheck="false"><button class="icon-button" aria-label="Open folder path">${icon('arrow')}</button></form><div id="picker-error" class="picker-error" role="alert"></div><div id="picker-content" class="picker-content"></div></section></div><footer class="picker-footer"><div id="picker-selection"><strong>Choose a recordings folder</strong><span>Original files are opened read-only.</span></div><button id="picker-use" class="btn btn-primary" disabled>Verify this folder ${icon('arrow')}</button></footer>`;
  document.body.append(dialog);
  const p={dialog,requests:new Set(),locations:[],probes:new Map(),queue:[],active:0,current:null,history:[],historyIndex:-1,generation:0,discovery:0,navigating:false,submitting:false,closed:false,trigger:document.activeElement};sourcePicker=p;
  $('#picker-close').onclick=()=>closeSourcePicker(p);
  dialog.oncancel=e=>{e.preventDefault();closeSourcePicker(p);};
  dialog.onclick=e=>{if(e.target===dialog){const r=dialog.getBoundingClientRect();if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)closeSourcePicker(p);}};
  dialog.onclose=()=>{p.closed=true;p.requests.forEach(c=>c.abort());dialog.remove();if(sourcePicker===p)sourcePicker=null;if(p.trigger?.isConnected)p.trigger.focus({preventScroll:true});};
  $('#picker-refresh').onclick=()=>loadLocations(p,true);
  $('#picker-path-form').onsubmit=e=>{e.preventDefault();let value=$('#picker-path').value.trim();if(p.current?.sourceRoot&&value.startsWith('SD card:/'))value=p.current.sourceRoot+value.slice('SD card:/'.length);navigateFolder(p,value);};
  $('#picker-back').onclick=()=>{if(p.historyIndex>0)navigateFolder(p,p.history[p.historyIndex-1],p.historyIndex-1);};
  $('#picker-up').onclick=()=>{if(p.current?.parent)navigateFolder(p,p.current.parent);};
  $('#picker-use').onclick=()=>usePickerFolder(p);
  pickerEmpty(p);openModal(dialog);loadLocations(p);
}
function closeSourcePicker(p){if(p.submitting)return;p.closed=true;p.requests.forEach(c=>c.abort());closeModal(p.dialog);}
async function pickerRequest(p,url,data,timeout=12000){
  const controller=new AbortController();p.requests.add(controller);const timer=setTimeout(()=>controller.abort(),timeout);
  try{return await api(url,data,controller.signal);}finally{clearTimeout(timer);p.requests.delete(controller);}
}
function pickerEmpty(p,location){
  const content=$('#picker-content',p.dialog);
  if(location){
    content.innerHTML=`<div class="picker-empty"><span class="picker-empty-icon">${icon('drive')}</span><h3>${location.canRead?'Read this Linux card':'Detected, but not mounted'}</h3><p>${location.canRead?'Open the card directly in Eufyler. macOS will ask for permission to read it; the card stays unmounted and read-only.':'This drive is visible to your computer, but its files aren’t accessible. Choose a readable recordings folder.'}</p><dl><div><dt>Device</dt><dd>${escapeHTML(location.device||location.name)}</dd></div>${location.format?`<div><dt>Format / partition</dt><dd>${escapeHTML(location.format)}</dd></div>`:''}${location.bytes?`<div><dt>Capacity</dt><dd>${bytesLabel(location.bytes)}</dd></div>`:''}</dl>${location.canRead?`<button id="picker-read-card" class="btn btn-primary">${icon('lock')}Read card</button>`:''}<p class="picker-empty-hint">You can also choose a readable copy of the recordings.</p></div>`;
    const read=$('#picker-read-card',p.dialog);if(read)read.onclick=()=>readPickerCard(p,location);
  }else content.innerHTML=`<div class="picker-empty"><span class="picker-empty-icon">${icon('folder')}</span><h3>Choose a location</h3><p>Connected drives are checked for recording headers. Open a drive or browse to a copied SD card folder.</p><div class="picker-check-key"><i></i>Recording headers found</div></div>`;
}
async function readPickerCard(p,location){
  if(p.authorizing||p.closed)return;
  p.authorizing=true;p.navigating=true;updatePickerSelection(p);
  const button=$('#picker-read-card',p.dialog);button.disabled=true;button.innerHTML='<i class="spin"></i>Waiting for macOS permission…';
  $('#picker-error',p.dialog).textContent='';
  try{
    const result=await pickerRequest(p,'/api/open-card',{device:location.device},125000);
    if(p.closed)return;
    Object.assign(location,{path:result.path,available:true,autoCheck:true,canRead:false,format:'ext4 · read-only'});
    p.authorizing=false;p.navigating=false;renderLocations(p);await navigateFolder(p,result.path);
  }catch(error){if(!p.closed){$('#picker-error',p.dialog).textContent=error.name==='AbortError'?'Card authorization timed out. Try opening the card again.':error.message;button.disabled=false;button.innerHTML=icon('lock')+'Read card';}}
  finally{p.authorizing=false;p.navigating=false;if(!p.closed)updatePickerSelection(p);}
}
async function loadLocations(p,recheck=false){
  if(p.authorizing)return;
  const generation=++p.discovery;$('#picker-refresh',p.dialog).disabled=true;$('#picker-discovery-note',p.dialog).textContent='Finding connected drives…';
  try{
    const data=await pickerRequest(p,'/api/locations');if(p.closed||generation!==p.discovery)return;
    p.locations=data.items;renderLocations(p);$('#picker-discovery-note',p.dialog).textContent=(data.warnings||[]).join(' ');
    if(recheck){for(const location of p.locations){if(p.probes.get(location.path)?.status!=='checking')p.probes.delete(location.path);}}
    for(const location of p.locations)if(location.available&&location.autoCheck)queueProbe(p,location.path);
    if(recheck&&p.current){p.probes.delete(p.current.path);queueProbe(p,p.current.path);}
  }catch(error){if(!p.closed){$('#picker-discovery-note',p.dialog).textContent='Drive discovery is unavailable. You can enter a folder path above.';if(!p.locations.length)$('#picker-locations',p.dialog).innerHTML='<p class="picker-discovery-note">No locations available.</p>';}}
  finally{if(!p.closed&&generation===p.discovery)$('#picker-refresh',p.dialog).disabled=false;}
}
function renderLocations(p){
  const group=(kind,title)=>{const items=p.locations.map((location,index)=>({location,index})).filter(({location})=>location.kind===kind);return items.length?`<div class="picker-location-group"><h3>${title}</h3>${items.map(({location:l,index})=>`<button class="picker-location" data-location="${index}">${icon(l.kind==='drive'?'drive':'folder')}<span><strong>${escapeHTML(l.name)}</strong><small>${escapeHTML(l.available?(l.kind==='drive'?'Ready to browse':l.path):'Not mounted')}</small></span><i class="picker-location-dot"></i></button>`).join('')}</div>`:'';};
  $('#picker-locations',p.dialog).innerHTML=group('drive','Connected drives')+group('folder','On this computer');
  $$('[data-location]',p.dialog).forEach(button=>button.onclick=()=>{
    if(p.submitting||p.authorizing)return;const location=p.locations[Number(button.dataset.location)];
    if(location.available)navigateFolder(p,location.path);
    else{p.generation++;p.current=null;p.navigating=false;$('#picker-path',p.dialog).value='';$('#picker-error',p.dialog).textContent='';pickerEmpty(p,location);updatePickerSelection(p);$$('[data-location]',p.dialog).forEach(b=>b.classList.toggle('selected',b===button));}
  });
  updatePickerChecks(p);
}
function queueProbe(p,path){
  if(!path||p.closed||p.probes.has(path))return;
  p.probes.set(path,{status:'checking',message:'Checking for recording headers…'});p.queue.push(path);updatePickerChecks(p);pumpPickerChecks(p);
}
function pumpPickerChecks(p){
  while(!p.closed&&p.active<2&&p.queue.length){
    const path=p.queue.shift();p.active++;
    pickerRequest(p,'/api/probe?path='+encodeURIComponent(path),undefined,7000).then(result=>{if(!p.closed)p.probes.set(path,result);}).catch(()=>{if(!p.closed)p.probes.set(path,{status:'unknown',message:'Quick check unavailable. You can still verify this folder.'});}).finally(()=>{p.active--;if(!p.closed){updatePickerChecks(p);pumpPickerChecks(p);}});
  }
}
function updatePickerChecks(p){
  if(p.closed)return;
  $$('[data-location]',p.dialog).forEach(button=>{
    const location=p.locations[Number(button.dataset.location)],check=p.probes.get(location.path),status=!location.available?'unmounted':check?.status||'idle';
    button.dataset.status=status;
    $('small',button).textContent=({found:'Recording headers found',checking:'Checking for recordings…',unsupported:'Unsupported recordings',unreadable:'Access unavailable',unknown:'No match in quick check',unmounted:'Not mounted'})[status]||(location.kind==='drive'?'Ready to browse':location.path);
    button.title=check?.message||location.path||location.device||location.name;
  });
  const status=$('#picker-folder-status',p.dialog),check=p.probes.get(p.current?.path);
  if(status){status.dataset.status=check?.status||'checking';status.innerHTML=`${check?.status==='checking'?'<i class="spin dark"></i>':icon(check?.status==='found'?'check':'folder')}<span>${escapeHTML(check?.message||'Checking for recording headers…')}</span>`;}
}
async function navigateFolder(p,path,historyIndex=null){
  if(p.closed||p.submitting||p.authorizing||!path)return;
  const generation=++p.generation;p.navigating=true;$('#picker-error',p.dialog).textContent='';$('#picker-content',p.dialog).classList.add('is-loading');updatePickerSelection(p);
  try{
    const data=await pickerRequest(p,'/api/browse?path='+encodeURIComponent(path));if(p.closed||generation!==p.generation)return;
    p.current=data;
    if(historyIndex!==null)p.historyIndex=historyIndex;
    else if(p.history[p.historyIndex]!==data.path){p.history=p.history.slice(0,p.historyIndex+1);p.history.push(data.path);p.historyIndex=p.history.length-1;}
    $('#picker-path',p.dialog).value=data.displayPath||data.path;
    $('#picker-content',p.dialog).innerHTML=`<div class="picker-folder-tools"><span>${data.entries.filter(e=>e.directory).length} folders · ${data.entries.filter(e=>!e.directory).length} files</span><input id="picker-filter" aria-label="Filter this folder" placeholder="Filter this folder" type="search"></div><div id="picker-folder-status" class="picker-folder-status" role="status"></div><div id="picker-entries" class="picker-entries" aria-label="Folder contents"></div>${data.truncated?'<p class="picker-truncated">Showing the first 1,000 entries. Enter a subfolder path to go further.</p>':''}`;
    $('#picker-filter',p.dialog).oninput=()=>renderPickerEntries(p);renderPickerEntries(p);queueProbe(p,data.path);updatePickerChecks(p);enter($('#picker-entries',p.dialog),{duration:220});
  }catch(error){if(!p.closed&&generation===p.generation)$('#picker-error',p.dialog).textContent=error.name==='AbortError'?'This folder is taking too long to respond. Check the drive connection.':error.message;}
  finally{if(!p.closed&&generation===p.generation){p.navigating=false;$('#picker-content',p.dialog).classList.remove('is-loading');updatePickerSelection(p);}}
}
function renderPickerEntries(p){
  const filter=$('#picker-filter',p.dialog).value.toLocaleLowerCase(),entries=p.current.entries.map((entry,index)=>({entry,index})).filter(({entry})=>entry.name.toLocaleLowerCase().includes(filter));
  $('#picker-entries',p.dialog).innerHTML=entries.length?entries.map(({entry:e,index})=>e.directory?`<button class="picker-entry" data-entry="${index}">${icon('folder')}<span>${escapeHTML(e.name)}</span><small>Folder</small>${icon('arrow')}</button>`:`<div class="picker-entry is-file">${icon('file')}<span>${escapeHTML(e.name)}</span><small>${e.bytes<1e6?`${Math.max(1,Math.round(e.bytes/1024))} KB`:bytesLabel(e.bytes)}</small></div>`).join(''):`<div class="picker-no-files">${filter?'No names match this filter.':'This folder has no visible files or folders.'}</div>`;
  $$('[data-entry]',p.dialog).forEach(button=>button.onclick=()=>navigateFolder(p,p.current.entries[Number(button.dataset.entry)].path));
}
function updatePickerSelection(p){
  if(p.closed)return;
  const current=p.current,disabled=p.navigating||p.submitting||p.authorizing;
  $('#picker-use',p.dialog).disabled=!current||disabled;
  $('#picker-use',p.dialog).innerHTML=p.submitting?'<i class="spin"></i>Starting verification…':'Verify this folder '+icon('arrow');
  $('#picker-back',p.dialog).disabled=p.historyIndex<=0||disabled;
  $('#picker-up',p.dialog).disabled=!current?.parent||disabled;
  $('#picker-selection',p.dialog).innerHTML=current?`<strong>${escapeHTML((current.displayPath||current.path).split(/[\\/]/).filter(Boolean).at(-1)||current.path)}</strong><span title="${escapeHTML(current.displayPath||current.path)}">${escapeHTML(current.displayPath||current.path)}</span>`:'<strong>Choose a recordings folder</strong><span>Original files are opened read-only.</span>';
  $$('[data-location]',p.dialog).forEach(button=>button.classList.toggle('selected',p.locations[Number(button.dataset.location)].path===current?.path));
}
async function usePickerFolder(p){
  if(!p.current||p.navigating||p.submitting)return;p.submitting=true;updatePickerSelection(p);
  try{await pickerRequest(p,'/api/scan',{path:p.current.path});selectionStart=null;selectionEnd=null;currentMs=0;currentExport=null;stopPlayback();renderedPhase='';p.submitting=false;closeSourcePicker(p);await refresh();}
  catch(error){if(!p.closed){$('#picker-error',p.dialog).textContent=error.message;p.submitting=false;updatePickerSelection(p);}}
}
async function refresh(){
  if(refreshing||quitting)return;refreshing=true;
  try{state=await api('/api/state');library=state.library;if(renderedPhase!==state.phase){const old=renderedPhase;renderedPhase=state.phase;if(state.phase==='scanning'){selectionStart=null;selectionEnd=null;currentMs=0;currentExport=null;}if(state.phase==='ready'){serialValue='';renderViewer();if(old!=='ready')loadPlayback(currentMs,false);}else renderIntro(old);}
  else if(state.phase==='scanning'){$('#scan-count').textContent=state.scan?.discovering?'Finding recording files…':`${state.scanCount}${state.scan?.total?' of '+state.scan.total:''} recordings checked`;$('#scan-name').textContent=state.scanName;updateOverview();}
  else if($('#intro-error'))$('#intro-error').textContent=state.error;
  }catch(error){if(!state)$('#app').innerHTML=`<main class="quit-screen"><h1>Eufyler is not running.</h1><p>Launch the Eufyler app again to reconnect.</p></main>`;else if(!quitting)toast('Connection to Eufyler was interrupted. Check that the local app is still running.');}
  finally{refreshing=false;}
}

function dayRecords(){return dateCoverage(library.intervals).map(d=>({...d,count:library.recordings.filter(r=>r.end>d.start&&r.start<d.end).length,first:d.intervals[0].start}));}
function eventPanel(){
  const all=library.events||[],b=dayBounds(),events=all.filter(e=>e.start<b.end&&e.end>b.start),unsupported=library.unsupportedEvents||0;
  return `<section class="event-panel" id="event-panel" aria-label="Recorded events"><div class="event-heading"><h2>Events</h2>${all.length?`<span>${events.length}</span>`:''}</div>${events.length?`<p class="event-note">Clips in event folders</p><div class="event-list">${events.map(e=>`<button data-event="${e.record}"><i></i><span><strong>${clockLabel(e.start)}</strong><small>${durationLabel(e.end-e.start)} · Event clip</small></span>${icon('arrow')}</button>`).join('')}</div>`:`<p class="event-note">${all.length?'No event clips on this date.':unsupported?'Event files found.':'No event metadata found in this folder.'}</p>`}${unsupported?`<p class="event-note">${unsupported} event ${unsupported===1?'file uses a format':'files use formats'} not yet supported.</p>`:!all.length?'<p class="event-hint">Separate event folders may be present elsewhere on the SD card.</p>':''}</section>`;
}
function chooseEvent(id){const event=library.events.find(e=>e.record===Number(id));if(!event)return;selectionStart=event.start;selectionEnd=event.end;updateSelection();loadPlayback(event.start,false);}
function bindEvents(){$$('[data-event]').forEach(el=>el.onclick=()=>chooseEvent(el.dataset.event));}
function selectionToolbar(){return `<div class="selection-toolbar"><div class="selection-actions"><button id="set-start" aria-label="Set start" title="Set selection start at playhead (I)"><span class="range-bracket">[</span>Set start</button><button id="set-end" aria-label="Set end" title="Set selection end at playhead (O)" disabled>Set end<span class="range-bracket">]</span></button></div><div class="selection-summary" id="selection-summary" aria-live="polite">Set a start and end to export a range</div><button id="clear-selection" class="selection-clear hidden" aria-label="Clear selection">${icon('close')}</button></div>`;}
function dayBounds(){const d=new Date(selectedDay+'T00:00:00');const start=d.getTime();d.setDate(d.getDate()+1);return {start,end:d.getTime()};}
function renderViewer(){
  disposeIntro();modalResizeStop?.();modalResizeStop=null;
  const remembered=Number(sessionStorage.getItem('eufyler-time'));
  if(!currentMs||currentMs<library.intervals[0].start||currentMs>library.intervals.at(-1).end)currentMs=remembered>=library.intervals[0].start&&remembered<library.intervals.at(-1).end?remembered:library.intervals[0].start;
  selectedDay=dayKey(currentMs);
  $('#app').innerHTML=header()+`<main class="viewer-shell"><div class="viewer-heading"><div class="viewer-title"><div class="eyebrow">RECORDINGS</div><h1 id="viewer-date">${dateLabel(currentMs)}</h1></div><div class="viewer-heading-actions"><div class="camera-info" aria-label="Camera information"><span class="camera-icon">${icon('film')}</span><div><strong>Camera <span>· Video + audio</span></strong><small>${library.recordings.length} files · ${bytesLabel(library.bytes)} <span title="Source folder">· ${escapeHTML(library.name)}</span></small></div></div><button id="open-export" class="btn btn-accent">${icon('download')}Export footage</button></div></div><div class="viewer-layout"><aside class="sidebar"><div class="side-label">Recorded days</div><nav class="days" aria-label="Recording dates">${dayRecords().map(d=>`<button class="day-button ${d.key===selectedDay?'active':''}" data-day="${d.key}"><span><strong>${new Date(d.start).toLocaleDateString(undefined,{day:'numeric',month:'short',year:'numeric'})}</strong><small>${durationLabel(d.duration)} · ${d.count} files</small></span>${icon('arrow')}</button>`).join('')}</nav>${eventPanel()}</aside><section class="viewer-main"><div class="video-stage" id="video-stage"><video id="video" playsinline preload="auto" aria-label="Recorded camera footage"></video><span class="video-label"><i class="dot"></i>RECORDED FOOTAGE</span><div id="video-overlay" class="video-overlay"><i class="spin"></i><span>Opening your recording…</span></div></div><div class="transport"><div class="transport-left"><button id="back-ten" class="icon-button" title="Back 10 seconds" aria-label="Back 10 seconds">${icon('back')}</button><button id="play-pause" class="icon-button play-button" title="Play" aria-label="Play">${icon('play')}</button><button id="forward-ten" class="icon-button" title="Forward 10 seconds" aria-label="Forward 10 seconds">${icon('forward')}</button><time id="current-clock" class="time-display">${clockLabel(currentMs)}</time></div><div class="transport-right"><input id="time-jump" class="time-jump" type="time" step="1" value="${clockLabel(currentMs)}" aria-label="Jump to recording time"><i class="transport-divider"></i><select id="speed" class="speed-select" aria-label="Playback speed"><option value="0.5">0.5×</option><option value="1" selected>1×</option><option value="2">2×</option><option value="4">4×</option></select><button id="mute" class="icon-button" title="Mute" aria-label="Mute">${icon('volume')}</button><button id="fullscreen" class="icon-button" title="Fullscreen" aria-label="Fullscreen">${icon('full')}</button></div></div><div class="timeline-top"><div class="timeline-title">Recording timeline <small>Click to seek</small></div><div class="zoom-control" aria-label="Timeline scale"><button data-zoom="day" class="active">Day</button><button data-zoom="hour">Hour</button><button data-zoom="quarter">15 min</button><button data-zoom="minute">1 min</button></div></div><div id="timeline"></div>${selectionToolbar()}<div class="timeline-bottom"><div class="legend"><span><i></i>Recorded</span><span><i class="empty"></i>No footage</span>${library.events.length?'<span><i class="event-legend"></i>Event clip</span>':''}</div><span>${escapeHTML(timeZone)}</span></div></section></div><footer class="viewer-foot"><span>Fully local</span><span>Space to play / pause · ← → to skip · I / O to mark range</span></footer></main>${exportDialog()}`;
  bindHeader();renderTimeline();bindEvents();
  $('#set-start').onclick=()=>markSelection('start');$('#set-end').onclick=()=>markSelection('end');$('#clear-selection').onclick=()=>{selectionStart=null;selectionEnd=null;updateSelection();};updateSelection();
  $$('.day-button').forEach(b=>b.onclick=()=>{selectedDay=b.dataset.day;const start=dayRecords().find(d=>d.key===selectedDay).first;selectDay(selectedDay);loadPlayback(start,desiredPlaying);});
  $('#play-pause').onclick=togglePlay;$('#video').onclick=togglePlay;
  $('#back-ten').onclick=()=>loadPlayback(Math.max(library.intervals[0].start,currentMs-10000),desiredPlaying);
  $('#forward-ten').onclick=()=>loadPlayback(Math.min(library.intervals.at(-1).end-100,currentMs+10000),desiredPlaying);
  $('#mute').onclick=()=>{const v=$('#video');v.muted=!v.muted;$('#mute').innerHTML=icon(v.muted?'mute':'volume');$('#mute').setAttribute('aria-label',v.muted?'Unmute':'Mute');};
  $('#speed').onchange=()=>{$('#video').playbackRate=Number($('#speed').value);};
  $('#fullscreen').onclick=()=>{const v=$('#video');if(v.requestFullscreen)v.requestFullscreen().catch(()=>{});else if(v.webkitEnterFullscreen)v.webkitEnterFullscreen();};
  $('#time-jump').onchange=()=>{const ms=new Date(selectedDay+'T'+$('#time-jump').value).getTime();if(Number.isFinite(ms))loadPlayback(ms,desiredPlaying);};
  $$('[data-zoom]').forEach(b=>b.onclick=()=>{zoom=b.dataset.zoom;$$('[data-zoom]').forEach(x=>x.classList.toggle('active',x===b));renderTimeline();});
  $('#video').addEventListener('timeupdate',updateClock);$('#video').addEventListener('play',()=>{desiredPlaying=true;updatePlayButton();});$('#video').addEventListener('pause',()=>{if(!$('#video-overlay')?.classList.contains('hidden'))return;desiredPlaying=false;updatePlayButton();});
  $('#video').addEventListener('loadeddata',()=>$('#video-overlay')?.classList.add('hidden'));
  $('#video').addEventListener('waiting',()=>{if(playback&&nextSegment<playback.segments.length)pump();});
  $('#video').addEventListener('ended',()=>{desiredPlaying=false;updatePlayButton();});
  $('#video').addEventListener('error',()=>{const error=$('#video').error;if(error&&playback)showVideoError('This browser could not play this recording. Try reopening Eufyler in a current Chrome, Edge, or Safari browser.');});
  $('#open-export').onclick=openExport;bindExport();enter($('.viewer-heading'),{duration:400});enter($('.viewer-layout'),{duration:500,delay:50});
}
function selectDay(key){selectedDay=key;$$('.day-button').forEach(b=>b.classList.toggle('active',b.dataset.day===key));$('#viewer-date').textContent=dateLabel(new Date(key+'T12:00:00').getTime());$('#event-panel').outerHTML=eventPanel();bindEvents();renderTimeline();}
function timelineBounds(){const day=dayBounds();if(zoom==='day')return day;const span=zoom==='hour'?3600000:zoom==='minute'?60000:900000;const inSelection=selectionStart!==null&&selectionEnd!==null&&selectionEnd-selectionStart<=span&&currentMs>=selectionStart&&currentMs<=selectionEnd;const center=dayKey(currentMs)===selectedDay?(inSelection?(selectionStart+selectionEnd)/2:currentMs):day.start;const start=Math.max(day.start,Math.min(day.end-span,center-span/2));return {start,end:start+span};}
function renderTimeline(){if(!$('#timeline')||selectionDragging)return;const b=timelineBounds(),span=b.end-b.start;$('#timeline').dataset.start=b.start;$('#timeline').dataset.end=b.end;const bars=library.intervals.filter(i=>i.end>b.start&&i.start<b.end).map(i=>{const start=Math.max(i.start,b.start),end=Math.min(i.end,b.end);return `<i class="recording-bar" style="left:${(start-b.start)/span*100}%;width:${(end-start)/span*100}%"></i>`;}).join('');$('#timeline').innerHTML=`<div class="timeline-track">${bars}<div id="selection-band" class="selection-band hidden"></div><button id="range-start" class="range-handle hidden" role="slider" aria-label="Selection start" tabindex="0"><span></span></button><button id="range-end" class="range-handle range-end hidden" role="slider" aria-label="Selection end" tabindex="0"><span></span></button>${(library.events||[]).filter(e=>e.start>=b.start&&e.start<b.end).map(e=>`<button class="event-marker" data-event="${e.record}" style="left:${(e.start-b.start)/span*100}%" aria-label="Event clip at ${clockLabel(e.start)}" title="Event clip · ${clockLabel(e.start)}"></button>`).join('')}<i class="timeline-cursor" id="timeline-cursor"></i><input class="timeline-input" id="timeline-range" type="range" min="${b.start}" max="${b.end-1}" value="${Math.max(b.start,Math.min(b.end,currentMs))}" step="1000" aria-label="Recording timeline"><div class="timeline-tip hidden" id="timeline-tip"></div></div><div class="timeline-ticks">${Array.from({length:5},(_,i)=>`<span>${i===4&&zoom==='day'?'24:00':zoom==='minute'?clockLabel(b.start+span*i/4):shortClock(b.start+span*i/4)}</span>`).join('')}</div>`;
  const input=$('#timeline-range');input.oninput=()=>{const at=Number(input.value);$('#timeline-tip').classList.remove('hidden');$('#timeline-tip').textContent=clockLabel(at);$('#timeline-tip').style.left=(at-b.start)/span*100+'%';};input.onchange=()=>{$('#timeline-tip').classList.add('hidden');loadPlayback(Number(input.value),desiredPlaying);};input.onpointermove=e=>{const rect=input.getBoundingClientRect();const ratio=Math.max(0,Math.min(1,(e.clientX-rect.left)/rect.width));$('#timeline-tip').classList.remove('hidden');$('#timeline-tip').style.left=ratio*100+'%';$('#timeline-tip').textContent=clockLabel(b.start+ratio*span);};input.onpointerleave=()=>$('#timeline-tip').classList.add('hidden');bindRangeHandles();bindEvents();updateSelection();updateCursor();
}
function markSelection(edge){
  const time=Math.max(Math.ceil(library.intervals[0].start/1000)*1000,Math.min(Math.floor(library.intervals.at(-1).end/1000)*1000,Math.round(currentMs/1000)*1000));
  if(edge==='start'){selectionStart=time;if(selectionEnd!==null&&selectionEnd<=time)selectionEnd=null;}
  else{if(selectionStart===null)return;if(time<=selectionStart){toast('Move the playhead after the start of your selection.');return;}selectionEnd=time;if(zoom==='day'&&selectionEnd-selectionStart<=3600000){zoom=selectionEnd-selectionStart<=60000?'minute':selectionEnd-selectionStart<=900000?'quarter':'hour';$$('[data-zoom]').forEach(b=>b.classList.toggle('active',b.dataset.zoom===zoom));renderTimeline();}}
  updateSelection();
}
function updateSelection(){
  if(!$('#selection-summary'))return;
  const complete=selectionStart!==null&&selectionEnd!==null;
  $('#set-end').disabled=selectionStart===null;$('#set-start').classList.toggle('marked',selectionStart!==null);$('#set-end').classList.toggle('marked',selectionEnd!==null);$('#clear-selection').classList.toggle('hidden',selectionStart===null);
  const label=ms=>`${dayKey(ms)!==selectedDay?new Date(ms).toLocaleDateString(undefined,{day:'numeric',month:'short'})+' ':''}${clockLabel(ms)}`;
  $('#selection-summary').textContent=complete?`${label(selectionStart)} — ${label(selectionEnd)} · ${durationLabel(selectionEnd-selectionStart)}`:selectionStart!==null?`${label(selectionStart)} → Set the end at the playhead`:'Set a start and end to export a range';
  $('#selection-summary').classList.toggle('selected',complete);
  const timeline=$('#timeline'),start=Number(timeline.dataset.start),end=Number(timeline.dataset.end),pct=ms=>Math.max(0,Math.min(100,(ms-start)/(end-start)*100));
  const band=$('#selection-band');band.classList.toggle('hidden',!complete||selectionEnd<=start||selectionStart>=end);if(complete){band.style.left=pct(selectionStart)+'%';band.style.width=(pct(selectionEnd)-pct(selectionStart))+'%';}
  for(const edge of ['start','end']){const el=$('#range-'+edge),value=edge==='start'?selectionStart:selectionEnd;el.classList.toggle('hidden',value===null||value<start||value>end);if(value!==null){el.style.left=pct(value)+'%';el.setAttribute('aria-valuenow',Math.round(value/1000));el.setAttribute('aria-valuemin',Math.ceil(library.intervals[0].start/1000));el.setAttribute('aria-valuemax',Math.floor(library.intervals.at(-1).end/1000));el.setAttribute('aria-valuetext',dateLabel(value)+' '+clockLabel(value));el.title=(edge==='start'?'Start: ':'End: ')+clockLabel(value);}}
}
function moveRangeEdge(edge,at){
  const first=Math.ceil(library.intervals[0].start/1000)*1000,last=Math.floor(library.intervals.at(-1).end/1000)*1000;
  at=Math.max(first,Math.min(last,Math.round(at/1000)*1000));
  if(edge==='start')selectionStart=Math.min(at,selectionEnd===null?last:selectionEnd-1000);else selectionEnd=Math.max(at,selectionStart+1000);
  updateSelection();
}
function bindRangeHandles(){
  for(const edge of ['start','end']){const el=$('#range-'+edge);let bounds,rect;
    el.onpointerdown=e=>{if(e.button!==0)return;e.preventDefault();e.stopPropagation();selectionDragging=true;bounds={start:Number($('#timeline').dataset.start),end:Number($('#timeline').dataset.end)};rect=$('.timeline-track').getBoundingClientRect();el.setPointerCapture(e.pointerId);el.focus();};
    el.onpointermove=e=>{if(!el.hasPointerCapture(e.pointerId))return;moveRangeEdge(edge,bounds.start+Math.max(0,Math.min(1,(e.clientX-rect.left)/rect.width))*(bounds.end-bounds.start));};
    const release=e=>{if(el.hasPointerCapture(e.pointerId))el.releasePointerCapture(e.pointerId);selectionDragging=false;};el.onpointerup=release;el.onpointercancel=release;
    el.onkeydown=e=>{const direction=['ArrowLeft','ArrowDown'].includes(e.key)?-1:['ArrowRight','ArrowUp'].includes(e.key)?1:0;if(!direction)return;e.preventDefault();moveRangeEdge(edge,(edge==='start'?selectionStart:selectionEnd)+direction*(e.shiftKey?10000:1000));};
  }
}
function updateCursor(){const el=$('#timeline'),cursor=$('#timeline-cursor');if(!el||!cursor)return;const start=Number(el.dataset.start),end=Number(el.dataset.end);cursor.style.left=Math.max(0,Math.min(100,(currentMs-start)/(end-start)*100))+'%';cursor.classList.toggle('hidden',currentMs<start||currentMs>end);if(document.activeElement!==$('#timeline-range'))$('#timeline-range').value=currentMs;}
function updatePlayButton(){const b=$('#play-pause');if(!b)return;b.innerHTML=icon(desiredPlaying?'pause':'play');b.setAttribute('aria-label',desiredPlaying?'Pause':'Play');b.title=desiredPlaying?'Pause':'Play';}
async function togglePlay(){const v=$('#video');if(!v)return;if(v.paused){desiredPlaying=true;await v.play().catch(()=>{});}else{desiredPlaying=false;v.pause();}updatePlayButton();}
function stopPlayback(){playbackGeneration++;controller?.abort();controller=null;clearInterval(pumpTimer);pumpTimer=null;playback=null;pumping=false;sourceBuffer=null;mediaSource=null;const v=$('#video');if(v){v.pause();v.removeAttribute('src');v.load();}if(objectURL){URL.revokeObjectURL(objectURL);objectURL=null;}}
function showVideoError(message){const el=$('#video-overlay');if(!el)return;el.classList.remove('hidden');el.innerHTML=`${icon('film')}<span>${escapeHTML(message)}</span><button id="retry-video" class="text-button">Try again</button>`;$('#retry-video').onclick=()=>loadPlayback(currentMs,desiredPlaying);}
function waitSourceOpen(source,signal){return new Promise((resolve,reject)=>{const done=()=>{cleanup();resolve();};const fail=()=>{cleanup();reject(new DOMException('Aborted','AbortError'));};const cleanup=()=>{source.removeEventListener('sourceopen',done);signal.removeEventListener('abort',fail);};source.addEventListener('sourceopen',done,{once:true});signal.addEventListener('abort',fail,{once:true});});}
function updateBuffer(action,signal){return new Promise((resolve,reject)=>{const buffer=sourceBuffer;if(!buffer||signal.aborted){reject(new DOMException('Aborted','AbortError'));return;}const cleanup=()=>{buffer.removeEventListener('updateend',done);buffer.removeEventListener('error',error);signal.removeEventListener('abort',abort);};const done=()=>{cleanup();resolve();};const error=()=>{cleanup();reject(new Error('The browser could not read this video segment.'));};const abort=()=>{cleanup();reject(new DOMException('Aborted','AbortError'));};buffer.addEventListener('updateend',done,{once:true});buffer.addEventListener('error',error,{once:true});signal.addEventListener('abort',abort,{once:true});try{action(buffer);}catch(e){cleanup();reject(e);}});}
async function loadPlayback(at,play=false){
  stopPlayback();const generation=playbackGeneration;controller=new AbortController();const signal=controller.signal;desiredPlaying=play;currentMs=at;lastShownSegment=-1;updatePlayButton();updateCursor();
  const overlay=$('#video-overlay');overlay.classList.remove('hidden');overlay.innerHTML='<i class="spin"></i><span>Opening your recording…</span>';
  try{const p=await api('/api/playback?at='+Math.round(at),undefined,signal);if(generation!==playbackGeneration)return;const MSE=window.MediaSource||window.ManagedMediaSource;if(!MSE||!MSE.isTypeSupported(p.mime)){throw new Error('This browser does not support this recording format. Please use a current Chrome, Edge, or Safari browser.');}
    playback=p;nextSegment=0;const first=p.segments[0];if(first.start>at+1500)toast(`No footage at that time. Jumped to ${clockLabel(first.start)}.`);currentMs=first.start+p.offset*1000;if(dayKey(currentMs)!==selectedDay)selectDay(dayKey(currentMs));
    mediaSource=new MSE();objectURL=URL.createObjectURL(mediaSource);$('#video').src=objectURL;await waitSourceOpen(mediaSource,signal);if(generation!==playbackGeneration)return;sourceBuffer=mediaSource.addSourceBuffer(p.mime);mediaSource.duration=p.duration;const init=Uint8Array.from(atob(p.init),c=>c.charCodeAt(0));await updateBuffer(b=>b.appendBuffer(init),signal);await pump(true,generation);if(generation!==playbackGeneration)return;
    $('#video').currentTime=p.offset;$('#video').playbackRate=Number($('#speed').value);if(desiredPlaying)await $('#video').play().catch(()=>{desiredPlaying=false;updatePlayButton();});pumpTimer=setInterval(()=>pump(false,generation),400);updateClock();
  }catch(error){if(error.name!=='AbortError'&&generation===playbackGeneration)showVideoError(error.message);}
}
async function pump(initial=false,generation=playbackGeneration){
  if(pumping||!playback||!controller||controller.signal.aborted||!sourceBuffer||mediaSource?.readyState!=='open')return;pumping=true;const signal=controller.signal;
  try{const v=$('#video');const target=(initial?playback.offset:v.currentTime)+(initial?8:24);
    while(nextSegment<playback.segments.length&&playback.segments[nextSegment].base/1000<target){if(generation!==playbackGeneration)return;const s=playback.segments[nextSegment];const response=await fetch(`/api/segment?record=${s.record}&point=${s.point}&base=${s.base}`,{signal});if(!response.ok){let e=await response.json();throw new Error(e.error||'Unable to read the SD card.');}const data=await response.arrayBuffer();if(generation!==playbackGeneration)return;
      if(v.currentTime>45&&sourceBuffer.buffered.length&&sourceBuffer.buffered.start(0)<v.currentTime-35)await updateBuffer(b=>b.remove(0,v.currentTime-30),signal);
      await updateBuffer(b=>b.appendBuffer(data),signal);nextSegment++;
    }
    if(nextSegment===playback.segments.length&&mediaSource.readyState==='open'&&!sourceBuffer.updating){mediaSource.endOfStream();clearInterval(pumpTimer);}
  }catch(error){if(error.name!=='AbortError'&&generation===playbackGeneration)showVideoError(error.message);}finally{if(generation===playbackGeneration)pumping=false;}
}
function updateClock(){if(!playback||!$('#video'))return;const elapsed=$('#video').currentTime*1000;let lo=0,hi=playback.segments.length;while(lo<hi){const m=(lo+hi)>>1;if(playback.segments[m].base<=elapsed)lo=m+1;else hi=m;}const index=Math.max(0,lo-1),s=playback.segments[index];currentMs=Math.min(s.end,s.start+Math.max(0,elapsed-s.base));if(lastShownSegment>=0&&index!==lastShownSegment&&index===lastShownSegment+1){const prev=playback.segments[lastShownSegment];if(s.start-prev.end>2000)toast(`Recording gap skipped · continuing at ${clockLabel(s.start)}`);}lastShownSegment=index;
  $('#current-clock').textContent=clockLabel(currentMs);if(document.activeElement!==$('#time-jump'))$('#time-jump').value=clockLabel(currentMs);if(dayKey(currentMs)!==selectedDay)selectDay(dayKey(currentMs));sessionStorage.setItem('eufyler-time',Math.round(currentMs));updateCursor();
}

function exportDialog(){return `<dialog class="modal" id="export-dialog" aria-labelledby="export-title"><div class="modal-inner"><div class="modal-head"><h2 id="export-title">Export footage</h2><button id="close-export" class="icon-button" aria-label="Close export dialog">${icon('close')}</button></div><div class="modal-body"><div id="export-form-panel"><p class="modal-description">Choose a start and end time. We’ll prepare one MP4 with the original video and audio.</p><div class="modal-fields"><label class="field"><span>From</span><input id="export-from" type="datetime-local" step="1" required></label><label class="field"><span>To</span><input id="export-to" type="datetime-local" step="1" required></label></div><div class="duration-row"><label class="field"><span>Clip length</span><input id="export-length" type="number" min="1" step="1" value="60" aria-label="Clip length in seconds"></label><span class="duration-unit">seconds</span><div class="preset-buttons"><button data-length="30">30s</button><button data-length="60">1m</button><button data-length="300">5m</button></div></div><div class="export-summary"><div class="summary-line"><span>Footage available</span><strong id="plan-duration">—</strong></div><div class="summary-line"><span>Timezone</span><strong>${escapeHTML(timeZone)}</strong></div><p id="range-note" class="range-note"></p></div><div id="export-error" class="error-message" role="alert"></div><button id="prepare-export" class="btn btn-primary btn-wide" disabled>${icon('download')}Prepare MP4</button></div><div id="export-progress-panel" class="hidden"><p class="modal-description">Preparing your clip locally. You can close this dialog and keep watching.</p><div class="progress-track" role="progressbar" aria-label="Export progress" aria-valuemin="0" aria-valuemax="100"><div class="progress-fill" id="export-progress-fill"></div></div><div class="export-progress-top"><span id="export-progress-label">Preparing footage…</span><strong id="export-progress-number">0%</strong></div><button id="cancel-export" class="text-button quiet-link">Cancel export</button><div id="export-job-error" class="error-message" role="alert"></div></div><div id="export-ready-panel" class="hidden"><div class="success-icon">${icon('check')}</div><div class="ready-copy"><h3>Export ready</h3><p id="export-ready-description"></p></div><div id="export-filename" class="filename"></div><a id="download-export" class="btn btn-primary btn-wide" download>${icon('download')}Save MP4</a><button id="new-export" class="text-button quiet-link">New export</button></div></div></div></dialog>`;}
function bindExport(){
  modalResizeStop=fitHeight($('#export-dialog'),$('.modal-inner'));$('#export-dialog').addEventListener('cancel',e=>{e.preventDefault();closeModal(e.currentTarget);});
  $('#close-export').onclick=()=>closeModal($('#export-dialog'));$('#export-dialog').onclick=e=>{if(e.target===$('#export-dialog')){const r=e.target.getBoundingClientRect();if(e.clientX<r.left||e.clientX>r.right||e.clientY<r.top||e.clientY>r.bottom)closeModal(e.target);}};
  $('#export-from').oninput=()=>{const start=parseInput($('#export-from').value),length=Number($('#export-length').value)*1000;if(Number.isFinite(start)&&length>0){$('#export-to').value=localInput(Math.min(library.intervals.at(-1).end,start+length));$('#export-length').value=Math.max(1,Math.round((parseInput($('#export-to').value)-start)/1000));}schedulePlan();};
  $('#export-to').oninput=()=>{$('#export-length').value=Math.max(1,Math.round((parseInput($('#export-to').value)-parseInput($('#export-from').value))/1000));schedulePlan();};
  const changeLength=()=>{const start=parseInput($('#export-from').value),length=Number($('#export-length').value);if(Number.isFinite(start)&&length>0){const end=Math.min(library.intervals.at(-1).end,start+length*1000);$('#export-to').value=localInput(end);$('#export-length').value=Math.max(1,Math.floor((end-start)/1000));}schedulePlan();};
  $('#export-length').oninput=changeLength;$$('[data-length]').forEach(b=>b.onclick=()=>{$('#export-length').value=b.dataset.length;changeLength();});
  $('#prepare-export').onclick=prepareExport;$('#cancel-export').onclick=async()=>{if(currentExport){await api(`/api/export/${currentExport.id}/cancel`,{});}};$('#new-export').onclick=()=>{currentExport=null;openExport();};
}
function exportPanel(name){const dialog=$('#export-dialog'),changed=dialog.dataset.panel!==name;dialog.dataset.panel=name;['form','progress','ready'].forEach(n=>$(`#export-${n}-panel`).classList.toggle('hidden',n!==name));$('#export-title').textContent=name==='form'?'Export footage':name==='progress'?'Preparing export':'Export ready';if(changed)enter($(`#export-${name}-panel`),{duration:300});}
function openExport(){
  const dialog=$('#export-dialog');openModal(dialog);if(currentExport){renderExportJob(currentExport);return;}exportPanel('form');const first=library.intervals[0].start,last=library.intervals.at(-1).end;const start=selectionStart!==null?selectionStart:Math.max(Math.ceil(first/1000)*1000,Math.min(Math.floor(currentMs/1000)*1000,Math.floor(last/1000)*1000-1000));const end=selectionEnd!==null?selectionEnd:Math.min(Math.floor(last/1000)*1000,start+60000);
  for(const el of [$('#export-from'),$('#export-to')]){el.min=localInput(first);el.max=localInput(last);}
  $('#export-from').value=localInput(start);$('#export-to').value=localInput(end);$('#export-length').value=Math.round((end-start)/1000);$('#export-error').textContent='';schedulePlan();
}
function schedulePlan(){clearTimeout(planTimer);planGeneration++;const start=parseInput($('#export-from').value),end=parseInput($('#export-to').value);if(Number.isFinite(start)&&Number.isFinite(end)&&end>start&&start>=library.intervals[0].start-1000&&end<=library.intervals.at(-1).end+1000){selectionStart=start;selectionEnd=end;updateSelection();}exportPlan=null;$('#prepare-export').disabled=true;planTimer=setTimeout(updatePlan,220);}
async function updatePlan(){const generation=++planGeneration;const start=parseInput($('#export-from').value),end=parseInput($('#export-to').value);if(!Number.isFinite(start)||!Number.isFinite(end)||end<=start){$('#export-error').textContent='Choose an end time after the start time.';$('#plan-duration').textContent='—';return;}
  try{const plan=await api('/api/export/plan',{start,end});if(generation!==planGeneration)return;exportPlan=plan;$('#plan-duration').textContent=durationLabel(plan.duration);$('#range-note').textContent=plan.missing>1000?`${durationLabel(plan.missing)} of this range has no recording. Those gaps will be skipped in your clip.`:`${plan.files} recording ${plan.files===1?'file':'files'} · MP4 with sound`;$('#export-error').textContent='';$('#prepare-export').disabled=false;}
  catch(error){if(generation!==planGeneration)return;exportPlan=null;$('#plan-duration').textContent='—';$('#range-note').textContent='';$('#export-error').textContent=error.message;$('#prepare-export').disabled=true;}
}
async function prepareExport(){if(!exportPlan)return;$('#prepare-export').disabled=true;try{currentExport=await api('/api/export',{start:parseInput($('#export-from').value),end:parseInput($('#export-to').value)});renderExportJob(currentExport);clearInterval(exportPoll);exportPoll=setInterval(pollExport,500);}catch(error){$('#export-error').textContent=error.message;$('#prepare-export').disabled=false;}}
async function pollExport(){if(!currentExport)return;try{currentExport=await api('/api/export/'+currentExport.id);renderExportJob(currentExport);if(currentExport.status!=='running'){clearInterval(exportPoll);exportPoll=null;if(currentExport.status==='complete'&&!$('#export-dialog').open)toast('Your export is ready. Open Export footage to save it.');}}catch(error){toast(error.message);clearInterval(exportPoll);}}
function renderExportJob(job){
  if(job.status==='complete'){exportPanel('ready');$('#export-filename').textContent=job.filename;$('#export-ready-description').textContent=`${durationLabel(job.duration)} of footage, with sound and original image quality.`;$('#download-export').href=`/api/export/${job.id}/download`;$('#download-export').download=job.filename;}
  else if(job.status==='cancelled'){currentExport=null;exportPanel('form');$('#export-error').textContent='Export cancelled. Your original recordings are unchanged.';schedulePlan();}
  else{exportPanel('progress');const pct=Math.round(job.progress*100);$('#export-progress-fill').style.width=pct+'%';$('.progress-track').setAttribute('aria-valuenow',pct);$('#export-progress-number').textContent=pct+'%';$('#export-progress-label').textContent=pct>=99?'Finishing the MP4…':'Preparing footage…';$('#export-job-error').textContent=job.error||'';if(job.status==='error'){$('#cancel-export').textContent='Start again';$('#cancel-export').onclick=()=>{currentExport=null;openExport();};}}
}
document.addEventListener('keydown',e=>{if(state?.phase!=='ready'||document.querySelector('dialog[open]')||['INPUT','SELECT','TEXTAREA','BUTTON','SUMMARY','A'].includes(document.activeElement?.tagName))return;if(e.code==='Space'){e.preventDefault();togglePlay();}else if(e.code==='ArrowLeft'){e.preventDefault();$('#back-ten').click();}else if(e.code==='ArrowRight'){e.preventDefault();$('#forward-ten').click();}else if(e.code==='KeyI'){e.preventDefault();markSelection('start');}else if(e.code==='KeyO'){e.preventDefault();markSelection('end');}});
window.addEventListener('beforeunload',()=>{controller?.abort();});
await refresh();setInterval(()=>{if(state&&state.phase!=='ready'&&!quitting)refresh();},250);
