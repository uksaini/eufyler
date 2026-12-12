// All dates and input values in this test are synthetic.
import {chromium} from 'playwright';
import assert from 'node:assert/strict';
import fs from 'node:fs/promises';
await fs.mkdir('.build/screenshots',{recursive:true});
const browser=await chromium.launch({channel:'chrome',headless:true});
const page=await browser.newPage({viewport:{width:1440,height:1024},timezoneId:'UTC'});
const errors=[];page.on('pageerror',e=>errors.push(e.message));
const first=Date.UTC(2004,0,2,1),day=86400000;
const interval=n=>({start:first+n*day,end:first+n*day+(n+1)*3600000});
let fixture={phase:'scanning',error:'',scanCount:3,scanName:'Recording files',library:null,scan:{count:3,verified:3,bytes:120000000,total:30,activeStart:first,intervals:[interval(0)]}};
await page.route('**/api/state',r=>r.fulfill({json:fixture}));
const setDays=n=>{fixture.scan.intervals=Array.from({length:n},(_,i)=>interval(i));fixture.scan.activeStart=first+(n-1)*day;fixture.scan.verified=n*3;fixture.scanCount=n*3;};
try{
 await page.goto(process.env.EUFYLER_URL);
 await page.locator('.date-row.is-active').waitFor();
 await page.evaluate(()=>{window.scanRoot=document.querySelector('#scan-overview');window.firstDate=document.querySelector('.date-row');});
 await page.waitForTimeout(650);
 const bounds=await page.locator('#scan-overview').boundingBox();
 await page.mouse.move(bounds.x+bounds.width*.9,bounds.y+bounds.height*.3);
 await page.waitForFunction(()=>{const v=getComputedStyle(document.querySelector('.date-row.is-active .date-card')).transform;return v.startsWith('matrix3d(');});
 const pointerTransform=await page.locator('.date-row.is-active .date-card').evaluate(el=>getComputedStyle(el).transform);assert.notEqual(pointerTransform,'none');
 await page.screenshot({path:'.build/screenshots/motion-active.png',fullPage:true});
 const before=await page.locator('#scan-overview').evaluate(el=>el.getBoundingClientRect().height);
 setDays(2);
 await page.waitForFunction(()=>document.querySelectorAll('.date-row').length===2);
 assert.equal(await page.evaluate(()=>scanRoot===document.querySelector('#scan-overview')),true);
 assert.equal(await page.evaluate(()=>firstDate===document.querySelector('.date-list .date-row')),true);
 assert.equal(await page.locator('.date-list .date-row').count(),1);
 assert.equal(await page.locator('.date-row.is-active').getAttribute('data-date'),'2004-01-03');
 const during=await page.locator('#scan-overview').evaluate(el=>({height:el.getBoundingClientRect().height,target:parseFloat(el.style.height),animations:el.getAnimations().length}));
 assert.ok(during.target>before,'panel should grow for another date');
 assert.ok(during.height<during.target-1||during.animations>0,'panel expansion should animate');
 await page.waitForTimeout(700);
 const after=await page.locator('#scan-overview').evaluate(el=>el.getBoundingClientRect().height);assert.ok(after>before+30);
 await page.screenshot({path:'.build/screenshots/motion-list.png',fullPage:true});
 // Updates faster than the layout animation must not duplicate or lose dates.
 setDays(3);await page.waitForFunction(()=>document.querySelectorAll('.date-row').length===3);
 setDays(4);await page.waitForFunction(()=>document.querySelectorAll('.date-row').length===4);
 const intervals=[...fixture.scan.intervals];
 fixture={...fixture,phase:'locked',library:{name:'Card',recordings:intervals.map((i,id)=>({id,...i})),intervals,bytes:480000000,warnings:[],events:[],unsupportedEvents:0}};
 await page.getByRole('heading',{name:'Unlock recordings',exact:true}).waitFor();
 assert.equal(await page.evaluate(()=>scanRoot===document.querySelector('#scan-overview')),true);
 assert.equal(await page.locator('.date-row.is-active').count(),0);
 assert.equal(await page.locator('.date-list .date-row').count(),4);
 const formMotion=await page.locator('.intro-copy-inner').evaluate(el=>el.getAnimations().flatMap(a=>a.effect.getKeyframes()).map(k=>k.transform));
 assert.ok(formMotion.some(t=>/translateX\([1-9]/.test(t)),'unlock form should slide from the panel side');
 await page.waitForTimeout(800);
 await page.screenshot({path:'.build/screenshots/motion-unlock.png',fullPage:true});
 // Submitting / retrying must retain the same input instead of replaying entry.
 await page.locator('#serial').fill('1234567890123456');
 await page.evaluate(()=>window.serialNode=document.querySelector('#serial'));
 fixture={...fixture,phase:'unlocking'};await page.waitForFunction(()=>document.querySelector('#serial').disabled);
 fixture={...fixture,phase:'locked',error:'Check the serial number.'};await page.waitForFunction(()=>!document.querySelector('#serial').disabled);
 assert.equal(await page.evaluate(()=>serialNode===document.querySelector('#serial')),true);
 assert.equal(await page.locator('#serial').inputValue(),'1234567890123456');
 await page.setViewportSize({width:390,height:844});await page.waitForTimeout(650);
 assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
 await page.screenshot({path:'.build/screenshots/motion-mobile.png',fullPage:true});
 // A preference change during a closing dialog must finish closing it.
 await page.evaluate(async()=>{const motion=await import('/motion.js');const dialog=document.createElement('dialog');dialog.className='modal';dialog.textContent='Motion test';document.body.append(dialog);window.motionDialog=dialog;motion.openModal(dialog);motion.closeModal(dialog);});
 // Reduced motion applies to existing animations and all future states.
 await page.emulateMedia({reducedMotion:'reduce'});
 await page.waitForFunction(()=>!window.motionDialog.open);await page.evaluate(()=>motionDialog.remove());
 fixture={phase:'scanning',error:'',scanCount:3,scanName:'Checking',library:null,scan:{verified:3,bytes:120000000,total:30,activeStart:first,intervals:[interval(0)]}};
 await page.getByRole('heading',{name:'Checking recordings'}).waitFor();
 await page.mouse.move(330,500);
 assert.equal(await page.locator('.date-card').evaluate(el=>getComputedStyle(el).transform),'none');
 assert.equal(await page.locator('.date-card-float').evaluate(el=>getComputedStyle(el).animationName),'none');
 assert.equal(await page.evaluate(()=>document.getAnimations().filter(a=>a.playState==='running').length),0);
 setDays(2);await page.waitForFunction(()=>document.querySelectorAll('.date-row').length===2);
 assert.equal(await page.evaluate(()=>document.getAnimations().filter(a=>a.playState==='running').length),0);
 setDays(7);await page.waitForFunction(()=>document.querySelectorAll('.date-row').length===7);
 assert.equal(await page.locator('.date-list .date-row').first().getAttribute('data-date'),'2004-01-07');
 assert.ok(await page.locator('.date-list').evaluate(el=>el.scrollHeight>el.clientHeight),'long date lists should remain compact');
 assert.equal(await page.evaluate(()=>document.documentElement.scrollWidth>innerWidth),false);
 assert.deepEqual(errors,[]);
 console.log('MOTION CHECKS PASSED: persistent dates, parallax, active-to-list handoff, smooth height, rapid updates, unlock slide, retained input, mobile, reduced motion, interrupted modal close');
}catch(error){await page.screenshot({path:'.build/screenshots/motion-failure.png',fullPage:true});console.error(error);process.exitCode=1;}finally{await browser.close();}
