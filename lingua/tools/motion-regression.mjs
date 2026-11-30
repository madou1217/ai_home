import {mkdir,writeFile,mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const executablePath=process.env.LINGUA_BROWSER||undefined;
const evidence=resolve(process.env.LINGUA_EVIDENCE||'../.test-artifacts/lingua-v2');
const url=process.env.LINGUA_URL||'http://127.0.0.1:9527/ui/lingua/index.html';
await mkdir(evidence,{recursive:true});
const checks=[],errors=[],warnings=[];
function check(name,pass,detail){checks.push({name,pass:!!pass,detail});if(!pass)console.error('FAIL',name,detail);}
const browser=await chromium.launch({executablePath,headless:true});
try{
 const ctx=await browser.newContext({viewport:{width:1200,height:820},deviceScaleFactor:1});
 const p=await ctx.newPage();p.on('pageerror',e=>errors.push(e.message));p.on('console',m=>{if(m.type()==='warning')warnings.push(m.text())});
 await p.goto(url);await p.locator('#page h1').waitFor();
 const nav=name=>p.locator('.nav[data-page]').filter({hasText:name}).first();
 await nav('偏好设置').click();await p.locator('[data-lingua-change="changeMotion(this.value)"]').selectOption('full');await p.waitForTimeout(400);
 await nav('文本翻译').click();await p.waitForTimeout(400);
 const measure=async(interval,n)=>p.evaluate(async({interval,n})=>{
   const seq=['history','selection','glossary','extension','settings','files','ocr','translate'];
   let max=0,frames=[],last=performance.now(),stop=false,clickTimes=[];
   const frame=t=>{frames.push(t-last);last=t;if(!stop)requestAnimationFrame(frame)};requestAnimationFrame(frame);
   for(let i=0;i<n;i++){const start=performance.now();document.querySelector('.nav[data-page="'+seq[i%seq.length]+'"]').click();clickTimes.push(performance.now()-start);max=Math.max(max,document.querySelectorAll('.page-exit-layer').length);await new Promise(r=>setTimeout(r,interval))}
   await new Promise(r=>setTimeout(r,420));stop=true;
   frames=frames.slice(1).sort((a,b)=>a-b);
   return {interval,max,layers:document.querySelectorAll('.page-exit-layer').length,heading:document.querySelector('#page h1').textContent,frames:frames.length,frameP95:frames[Math.floor(frames.length*.95)],worstFrame:Math.max(...frames),clickP95:clickTimes.sort((a,b)=>a-b)[Math.floor(clickTimes.length*.95)]}
 },{interval,n});
 const normal=await measure(440,16),rapid=await measure(24,40);
 check('normal navigation no stale layers',normal.max<=1&&normal.layers===0&&normal.heading==='文本翻译',normal);
 check('stress navigation no stale layers',rapid.max<=1&&rapid.layers===0&&rapid.heading==='文本翻译',rapid);
 await p.locator('.searchbtn').click();await p.waitForTimeout(70);await p.keyboard.press('Escape');await p.waitForTimeout(55);await p.keyboard.press('Control+k');await p.waitForTimeout(400);
 check('modal reopen during exit',await p.locator('#overlay .modal').isVisible()&&await p.locator('.app').evaluate(e=>e.inert));
 await p.keyboard.press('Escape');await p.waitForTimeout(380);
 check('modal exit releases focus/inert',await p.locator('#overlay').evaluate(e=>e.classList.contains('hidden'))&&await p.locator('.app').evaluate(e=>!e.inert),await p.evaluate(()=>document.activeElement?.className));
 await nav('浏览器扩展').click();await p.waitForTimeout(380);
 for(const tab of ['网页翻译','高级','安装与连接','输入框','视频字幕','网站规则','网页翻译']){await p.locator('.tabs button').filter({hasText:tab}).first().click();await p.waitForTimeout(45)}
 await p.waitForTimeout(400);
 const tabs=await p.evaluate(()=>{const a=document.querySelector('.tabs .active'),i=document.querySelector('.tabs .motion-indicator');return {active:a?.textContent,delta:a&&i?Math.abs(a.getBoundingClientRect().left-i.getBoundingClientRect().left):999,indicators:document.querySelectorAll('.tabs .motion-indicator').length}});
 check('tab indicator settles',tabs.delta<1&&tabs.indicators===1,tabs);
 await nav('偏好设置').click();await p.waitForTimeout(380);const m=p.locator('[data-lingua-change="changeMotion(this.value)"]');
 await m.selectOption('off');await p.locator('.searchbtn').click();await p.keyboard.press('Escape');check('off closes modal immediately',await p.locator('#overlay').evaluate(e=>e.classList.contains('hidden')));
 check('off no running animation',await p.evaluate(()=>document.getAnimations().filter(a=>a.playState==='running').length===0));
 await m.selectOption('system');await p.emulateMedia({reducedMotion:'reduce'});await p.waitForTimeout(150);check('OS reduced motion',await p.locator('html').getAttribute('data-motion')==='reduced');
 await p.emulateMedia({reducedMotion:'no-preference'});await m.selectOption('full');
 await p.setViewportSize({width:941,height:672});await nav('浏览器扩展').click();await p.waitForTimeout(450);
 const fit=await p.evaluate(()=>{let e=document.querySelector('#content');return {width:e.clientWidth,scrollWidth:e.scrollWidth,docWidth:document.documentElement.scrollWidth,view:innerWidth}});
 check('small viewport no horizontal overflow',fit.scrollWidth<=fit.width+1&&fit.docWidth<=fit.view,fit);
 await p.screenshot({path:join(evidence,'motion-small-viewport.png')});
 await p.setViewportSize({width:1200,height:820});await nav('文本翻译').click();await p.waitForTimeout(450);
 for(let i=0;i<6;i++)await p.locator('#themeBtn').click();await p.waitForTimeout(400);
 check('theme transition settles',await p.locator('html').evaluate(e=>!e.classList.contains('theme-changing')));
 check('no JS errors',errors.length===0,errors);check('no browser warnings',warnings.length===0,warnings);
 await ctx.close();
}catch(e){check('web test completion',false,e.message);}finally{await browser.close();}
const dir=await mkdtemp(join(tmpdir(),'lingua-motion-edge-'));let ec;
try{
 const ext=resolve('dist/extension');ec=await chromium.launchPersistentContext(dir,{headless:true,executablePath,args:['--disable-extensions-except='+ext,'--load-extension='+ext]});
 let sw=ec.serviceWorkers()[0];if(!sw)sw=await ec.waitForEvent('serviceworker',{timeout:10000});
 const id=new URL(sw.url()).host,tab=await ec.newPage(),options=await ec.newPage();
 await tab.goto(url);await tab.waitForSelector('[data-lingua-ui]',{state:'attached'});
 await options.goto('chrome-extension://'+id+'/index.html');await options.locator('#page h1').waitFor();
 await options.locator('.nav[data-page=settings]').click();await options.locator('[data-lingua-change="changeMotion(this.value)"]').selectOption('off');
 await tab.waitForFunction(()=>document.querySelector('[data-lingua-ui]')?.dataset.linguaMotion==='off',{},{timeout:5000});
 check('extension content inherits off motion',true);
 const popup=await ec.newPage();await popup.goto('chrome-extension://'+id+'/popup.html');await popup.waitForFunction(()=>document.documentElement.dataset.motion==='off');
 check('extension popup inherits off motion',true);
 await options.locator('[data-lingua-change="changeMotion(this.value)"]').selectOption('reduced');
 await tab.waitForFunction(()=>document.querySelector('[data-lingua-ui]')?.dataset.linguaMotion==='reduced',{},{timeout:5000});
 await popup.reload();await popup.waitForFunction(()=>document.documentElement.dataset.motion==='reduced');
 check('extension content + popup inherits reduced motion',true);
}catch(e){check('extension motion propagation',false,e.message);}finally{if(ec)await ec.close();await rm(dir,{recursive:true,force:true});}
await writeFile(join(evidence,'motion-regression.json'),JSON.stringify({checks,errors,warnings},null,2));
console.log(JSON.stringify({checks,errors,warnings},null,2));if(checks.some(x=>!x.pass))process.exitCode=1;
