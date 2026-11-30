import {mkdir,writeFile,mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {resolve,join} from 'node:path';
import {pathToFileURL} from 'node:url';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const executablePath=process.env.LINGUA_BROWSER||undefined;
const evidence=resolve('../.test-artifacts/lingua-v2');await mkdir(evidence,{recursive:true});
const checks=[],errors=[],warnings=[];
function ck(name,pass,detail){checks.push({name,pass:!!pass,detail});if(!pass)console.error('FAIL',name,detail);}
const browser=await chromium.launch({executablePath,headless:true});
try{
 const p=await browser.newPage({viewport:{width:1200,height:820}});p.on('pageerror',e=>errors.push(e.message));p.on('console',m=>{if(m.type()==='warning')warnings.push(m.text())});
 await p.goto(pathToFileURL(resolve('dist/desktop/index.html')).href);await p.locator('#page h1').waitFor();await p.waitForTimeout(400);
 const source=p.getByRole('combobox',{name:'源语言'});await source.click();await p.locator('.lingua-select-menu:not(.closing)').waitFor();
 ck('menu open',await p.locator('.lingua-select-option').count()>2);
 await p.locator('.lingua-select-option').filter({hasText:'English'}).first().click();await p.waitForTimeout(220);ck('actual source change',await source.inputValue()==='en',await source.inputValue());
 await source.focus();await p.keyboard.press('ArrowDown');await p.locator('.lingua-select-menu:not(.closing)').waitFor();await p.keyboard.press('End');await p.keyboard.press('Enter');await p.locator('.lingua-select-menu').waitFor({state:'detached',timeout:3000});ck('keyboard selection and close',await source.inputValue()==='ru',await source.inputValue());
 await source.click();await p.keyboard.press('Escape');await p.waitForTimeout(200);ck('escape restores focus',await source.evaluate(e=>e===document.activeElement)&&await p.locator('.lingua-select-menu').count()===0);
 await source.click();await p.locator('#sourceText').click();await p.waitForTimeout(200);ck('outside click closes',await p.locator('.lingua-select-menu').count()===0);
 // Isolated select fixture exercises a 140-item list without inventing business model IDs.
 await p.evaluate(()=>{let e=document.createElement('select');e.id='select-fixture';e.setAttribute('aria-label','Large fixture');for(let i=0;i<140;i++){const o=new Option('Test option '+i,'test-'+i);e.add(o)}e.addEventListener('change',()=>e.dataset.changes=String(Number(e.dataset.changes||0)+1));document.querySelector('.topbar').append(e)});
 const fixture=p.locator('#select-fixture');await fixture.click();await p.locator('.lingua-select-search').fill('Test option 129');await p.locator('.lingua-select-option').filter({hasText:'Test option 129'}).click();await p.waitForTimeout(250);
 ck('large menu filter / exactly one change event',await fixture.inputValue()==='test-129'&&await fixture.getAttribute('data-changes')==='1',await fixture.inputValue());
 await fixture.evaluate(e=>e.remove());
 await p.locator('.nav[data-page=extension]').click();await p.waitForTimeout(400);await p.locator('.tabs button').filter({hasText:'网页翻译'}).first().click();await p.waitForTimeout(200);
 const sel=p.locator('select').filter({has:p.locator('option[value="段落上方"]')}).first();
 await sel.click();await p.locator('.lingua-select-option').filter({hasText:'段落上方'}).click();await p.waitForTimeout(300);ck('extension preference',await sel.inputValue()==='段落上方',await sel.inputValue());
 await p.locator('.tabs button').filter({hasText:'网站规则'}).first().click();await p.getByRole('button',{name:'新增规则'}).click();await p.waitForTimeout(350);
 const ms=p.locator('#overlay select').first();await ms.click();await p.locator('.lingua-select-menu:not(.closing)').waitFor();await p.keyboard.press('Escape');await p.waitForTimeout(200);ck('escape closes select only',await p.locator('#overlay .modal').isVisible());
 await p.keyboard.press('Escape');await p.waitForTimeout(300);ck('dialog closes next',await p.locator('#overlay').evaluate(e=>e.classList.contains('hidden')));
 await p.setViewportSize({width:957,height:699});await p.locator('.nav[data-page=translate]').click();await p.waitForTimeout(350);
 const geometry=await p.evaluate(()=>({brand:getComputedStyle(document.querySelector('.brand')).display,crumb:getComputedStyle(document.querySelector('.crumb b')).color,scroll:getComputedStyle(document.querySelector('.content'),'::-webkit-scrollbar').width,app:getComputedStyle(document.querySelector('.app')).borderRadius,overflow:document.querySelector('.content').scrollWidth-document.querySelector('.content').clientWidth}));
 ck('desktop visual structure',geometry.brand==='none'&&geometry.scroll==='7px'&&geometry.app==='12px'&&geometry.overflow<=1,geometry);
 await p.screenshot({path:join(evidence,'refined-desktop.png')});await source.click();await p.waitForTimeout(260);await p.screenshot({path:join(evidence,'refined-select.png')});await p.keyboard.press('Escape');
 await p.locator('#themeBtn').click();await p.waitForTimeout(400);await source.click();await p.waitForTimeout(260);await p.screenshot({path:join(evidence,'refined-select-dark.png')});await p.keyboard.press('Escape');
 ck('no JS errors',errors.length===0,errors);ck('no browser warnings',warnings.length===0,warnings);
}catch(e){ck('completed',false,e.message)}finally{await browser.close()}
let ctx;const profile=await mkdtemp(join(tmpdir(),'lingua-select-test-'));
try{
 const ext=resolve('dist/extension');ctx=await chromium.launchPersistentContext(profile,{headless:true,executablePath,args:['--disable-extensions-except='+ext,'--load-extension='+ext]});
 let sw=ctx.serviceWorkers()[0];if(!sw)sw=await ctx.waitForEvent('serviceworker',{timeout:10000});const id=new URL(sw.url()).host;
 const p=await ctx.newPage();await p.setViewportSize({width:320,height:350});await p.goto('chrome-extension://'+id+'/popup.html');
 const target=p.locator('#target');await target.click();await p.locator('.lingua-select-option').filter({hasText:'English'}).click();await p.waitForTimeout(350);
 ck('actual MV3 popup saves custom selection',await target.inputValue()==='English'&&await sw.evaluate(async()=>{const {linguaPreferences:p}=await chrome.storage.local.get('linguaPreferences');return p?.config?.target==='English'}));
 await p.reload();await p.waitForTimeout(300);ck('actual popup persistence',await target.inputValue()==='English');
}catch(e){ck('popup selection',false,e.message)}finally{if(ctx)await ctx.close();await rm(profile,{recursive:true,force:true});}
await writeFile(join(evidence,'refined-controls.json'),JSON.stringify({checks,errors,warnings},null,2));console.log(JSON.stringify({checks,errors,warnings},null,2));if(checks.some(x=>!x.pass))process.exitCode=1;
