import {animate,fitHeight,reducedMotion} from './motion.js';

// A keyed date list keeps both layout and pointer motion continuous while
// progress snapshots arrive. Completed dates reuse the same visible card.
export class ScanOverview {
  constructor(root) {
    this.root=root;this.rows=new Map();this.active=null;this.pointer={x:0,y:0,tx:0,ty:0};this.raf=0;
    root.innerHTML=`<div class="overview-inner"><div class="overview-heading"><h2>Recordings by date</h2><span class="scan-badge">SD card</span></div><div class="overview-total"><strong>—</strong><span>Available footage</span></div><div class="scan-date-stage"><div class="scan-active-slot"></div><div class="date-list" aria-label="Verified dates"></div><div class="chart-empty"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="M4 3h16v18H4zM8 3v18M16 3v18M4 8h4M4 16h4M16 8h4M16 16h4"/></svg><p>Dates and footage will appear here<br>when you choose a folder.</p></div></div><div class="overview-foot"><span><i></i>Verified footage</span><span class="scan-timezone"></span></div><p class="warning-note hidden"></p></div>`;
    this.slot=root.querySelector('.scan-active-slot');this.list=root.querySelector('.date-list');
    this.stopSize=fitHeight(root,root.firstElementChild);
    root.addEventListener('pointermove',this.onMove=e=>{
      if(e.pointerType!=='mouse'||reducedMotion.matches||!this.active)return;
      const rect=root.getBoundingClientRect();
      this.pointer.tx=Math.max(-1,Math.min(1,(e.clientX-rect.left)/rect.width*2-1));
      this.pointer.ty=Math.max(-1,Math.min(1,(e.clientY-rect.top)/rect.height*2-1));this.followPointer();
    });
    root.addEventListener('pointerleave',this.onLeave=()=>{this.pointer.tx=0;this.pointer.ty=0;this.followPointer();});
    reducedMotion.addEventListener('change',this.onPreference=()=>{if(reducedMotion.matches)this.resetPointer();});
  }
  resetPointer() {
    cancelAnimationFrame(this.raf);this.raf=0;this.pointer={x:0,y:0,tx:0,ty:0};
    for(const row of this.rows.values())row.card.style.transform='';
  }
  followPointer() {
    if(this.raf||reducedMotion.matches||!this.active)return;
    const frame=()=>{
      this.raf=0;if(!this.active||!this.root.isConnected)return;
      const p=this.pointer;p.x+=(p.tx-p.x)*.13;p.y+=(p.ty-p.y)*.13;
      this.active.card.style.transform=`perspective(900px) translate3d(${p.x*5}px,${p.y*3}px,0) rotateX(${-p.y*4}deg) rotateY(${p.x*5}deg)`;
      if(Math.abs(p.tx-p.x)+Math.abs(p.ty-p.y)>.005)this.raf=requestAnimationFrame(frame);
    };
    this.raf=requestAnimationFrame(frame);
  }
  createRow(day) {
    const el=document.createElement('div');el.className='date-row';el.dataset.date=day.key;
    el.innerHTML=`<div class="date-card"><div class="date-card-float"><div class="active-date-caption"><i></i>Reading date</div><div class="date-row-label"><time></time><strong></strong><span class="date-done" aria-label="Verified"><svg viewBox="0 0 24 24" aria-hidden="true"><path d="m5 12 4 4L19 6"/></svg></span></div><div class="date-amount" role="img"><i></i></div><div class="active-date-detail">Checking recording files</div></div></div>`;
    const row={el,card:el.firstElementChild,motion:null};this.rows.set(day.key,row);return row;
  }
  update(data) {
    const root=this.root,previous=new Map();
    for(const [key,row] of this.rows)previous.set(key,{rect:row.el.getBoundingClientRect(),active:row.el.classList.contains('is-active')});
    root.dataset.phase=data.phase;
    root.querySelector('.scan-badge').textContent=data.scanning?(data.discovering?'Finding files':'Verifying'):data.count?'Verified':'SD card';
    root.querySelector('.scan-badge').classList.toggle('is-scanning',data.scanning);
    root.querySelector('.overview-total strong').textContent=data.totalLabel;
    root.querySelector('.overview-total>span').textContent=data.summary;
    root.querySelector('.scan-timezone').textContent=data.timeZone;
    const warning=root.querySelector('.warning-note');warning.textContent=data.warning;warning.classList.toggle('hidden',!data.warning);
    root.querySelector('.chart-empty').classList.toggle('hidden',data.days.length>0);
    root.querySelector('.chart-empty p').textContent=data.scanning?'Finding recording dates…':'Dates and footage will appear here when you choose a folder.';
    const keys=new Set(data.days.map(d=>d.key));
    for(const [key,row] of this.rows)if(!keys.has(key)){row.motion?.cancel();row.el.remove();this.rows.delete(key);}
    const completed=[];let active=null;
    for(const day of data.days){
      const row=this.rows.get(day.key)||this.createRow(day),isActive=day.key===data.activeKey;
      row.el.classList.toggle('is-active',isActive);row.el.classList.toggle('is-complete',!isActive);
      row.el.querySelector('time').textContent=day.label;row.el.querySelector('time').dateTime=day.key;
      row.el.querySelector('strong').textContent=day.durationLabel;
      const amount=row.el.querySelector('.date-amount');amount.setAttribute('aria-label',day.label+': '+day.durationLabel+' verified');amount.firstElementChild.style.width=day.percent+'%';
      if(isActive){active=row;if(row.el.parentElement!==this.slot)this.slot.append(row.el);}
      else{row.card.style.transform='';completed.push(row);}
    }
    // New completions land immediately below the active date, even on large cards.
    completed.reverse();
    completed.forEach((row,i)=>{if(this.list.children[i]!==row.el)this.list.insertBefore(row.el,this.list.children[i]||null);});
    this.slot.classList.toggle('hidden',!active);this.list.classList.toggle('hidden',!completed.length);this.list.classList.toggle('is-scrollable',completed.length>5);
    this.active=active;if(!active)this.resetPointer();else this.followPointer();
    for(const [key,row] of this.rows){
      const old=previous.get(key),now=row.el.getBoundingClientRect();
      const changed=old&&old.active!==row.el.classList.contains('is-active');
      if(!old){row.motion=animate(row.el,[{opacity:0,transform:'translate3d(24px,-8px,0)'},{opacity:1,transform:'translate3d(0,0,0)'}],{duration:520});}
      else if(changed||Math.abs(old.rect.top-now.top)>1){
        // Layout transitions may be interrupted by a fast next date. Start from
        // the currently displayed position, never queue fake progress or delay IO.
        row.motion?.cancel();const target=row.el.getBoundingClientRect();
        row.motion=animate(row.el,[{opacity:1,transform:`translate3d(${old.rect.left-target.left}px,${old.rect.top-target.top}px,0)`},{opacity:1,transform:'translate3d(0,0,0)'}],{duration:560});
      }
    }
  }
  destroy(){this.stopSize();this.resetPointer();for(const row of this.rows.values())row.motion?.cancel();this.root.removeEventListener('pointermove',this.onMove);this.root.removeEventListener('pointerleave',this.onLeave);reducedMotion.removeEventListener('change',this.onPreference);}
}
