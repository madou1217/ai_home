import {mkdir,writeFile,mkdtemp,rm} from 'node:fs/promises';
import {tmpdir} from 'node:os';
import {join,resolve} from 'node:path';
import {createServer} from 'node:http';
const {chromium}=await import(process.env.PLAYWRIGHT_MODULE||'playwright');
const evidence=resolve('../.test-artifacts/lingua-v2');await mkdir(evidence,{recursive:true});
const checks=[],requests=[],errors=[];let ctx;
const check=(name,pass,detail)=>{checks.push({name,pass:!!pass,detail});if(!pass)console.error('FAIL',name,detail)};
const server=createServer(async(req,res)=>{
 res.setHeader('Access-Control-Allow-Origin','*');res.setHeader('Access-Control-Allow-Headers','Content-Type, Authorization');res.setHeader('Access-Control-Allow-Methods','GET,POST,OPTIONS');
 if(req.method==='OPTIONS'){res.writeHead(204).end();return;}
 if(req.url==='/fixture'){
  res.setHeader('Content-Type','text/html; charset=utf-8');res.end('<!doctype html><html><body style="font:20px Arial;padding:100px"><p id="selection">Good design makes a complex experience feel simple.</p><form><input type="text" value="Private form data"></form><p id="other">Another selectable sentence.</p></body></html>');return;
 }
 if(req.url==='/favicon.ico'){res.writeHead(204).end();return;}
 if(req.headers.authorization!=='Bearer fixture-only-key'){res.writeHead(401).end('{}');return;}
 if(req.url==='/v1/chat/completions'){
  let body='';for await(const chunk of req)body+=chunk;const p=JSON.parse(body);requests.push({text:p.messages?.[1]?.content,target:p.messages?.[0]?.content?.includes('Japanese')?'ja':'other',model:p.model,path:req.url});
  res.writeHead(200,{'Content-Type':'text/event-stream'});res.write('data: '+JSON.stringify({choices:[{index:0,delta:{content:'测试译文'}}]})+'\n\n');res.end('data: '+JSON.stringify({choices:[{index:0,delta:{},finish_reason:'stop'}]})+'\n\n'+'data: [DONE]\n\n');return;
 }
 if(req.url==='/v1/models'){res.setHeader('Content-Type','application/json');res.end(JSON.stringify({object:'list',data:[{id:'fixture-model',owned_by:'Fixture'}]}));return;}res.writeHead(404).end('{}');
});
await new Promise(r=>server.listen(0,'127.0.0.1',r));const endpoint='http://127.0.0.1:'+server.address().port;
const profile=await mkdtemp(join(tmpdir(),'lingua-selection-'));
try{
 const ext=resolve('dist/extension');
 ctx=await chromium.launchPersistentContext(profile,{headless:true,executablePath:process.env.LINGUA_BROWSER||undefined,args:['--disable-extensions-except='+ext,'--load-extension='+ext]});
 let sw=ctx.serviceWorkers()[0];if(!sw)sw=await ctx.waitForEvent('serviceworker',{timeout:10000});
 const id=new URL(sw.url()).host;
 await sw.evaluate(async endpoint=>{await chrome.storage.local.set({linguaApiConnection:{endpoint,apiKey:'fixture-only-key',model:'fixture-model'}})},endpoint);
 const opt=await ctx.newPage();await opt.setViewportSize({width:1200,height:850});opt.on('pageerror',e=>errors.push(e.message));
 await opt.goto('chrome-extension://'+id+'/index.html');await opt.locator('#page h1').waitFor();await opt.waitForTimeout(500);
 check('browser installation and connection center',await opt.locator('#page h1').textContent()==='浏览器扩展'&&await opt.locator('#pairingCode').isVisible());
 const imported={kind:'lingua-profile',version:1,endpoint,config:{selection:true,selectionTrigger:'选中文字后显示按钮',selectionDelay:0,selectionTarget:'日本語',selectionOriginal:true,selectionFont:16,selectionPosition:'优先上方',selectionContext:true,selectionMax:5000},rules:[],glossary:[],theme:'light',motion:'off'};
 await opt.locator('#pairingCode').fill(JSON.stringify(imported));await opt.locator('[data-workspace=import]').click();await opt.waitForTimeout(600);
 const stored=await sw.evaluate(async()=>{const p=await chrome.storage.local.get(['linguaPreferences','linguaApiConnection']);return {target:p.linguaPreferences.config.selectionTarget,kept:p.linguaApiConnection.apiKey==='fixture-only-key'};});
 check('profile import and same-server credential preservation',stored.target==='日本語'&&stored.kept,stored);
 check('no duplicate selection tab',await opt.locator('.tabs button').filter({hasText:/划词/}).count()===0);
 await opt.locator('.nav[data-page=selection]').click();await opt.waitForTimeout(350);
 check('single selection workspace',await opt.locator('#page h1').textContent()==='划词翻译'&&await opt.locator('.trigger-choice').count()===3);
 await opt.locator('.selection-advanced summary').click();await opt.waitForTimeout(180);
 check('advanced settings expand',await opt.locator('.selection-advanced').getAttribute('open')!==null);
 await opt.getByRole('spinbutton',{name:'触发延迟 (ms)'}).fill('150');await opt.getByRole('spinbutton',{name:'触发延迟 (ms)'}).press('Tab');await opt.waitForTimeout(300);
 check('advanced remains expanded after edit',await opt.locator('.selection-advanced').getAttribute('open')!==null);
 await opt.locator('[data-workspace=sample]').click();await opt.waitForFunction(()=>document.querySelector('.selection-output')?.textContent==='测试译文',{},{timeout:10000});
 check('selection preview uses actual transport',requests.some(r=>r.target==='ja'&&r.model==='fixture-model'&&r.path==='/v1/chat/completions'));
 await opt.screenshot({path:join(evidence,'selection-workspace.png')});
 const tab=await ctx.newPage();await tab.setViewportSize({width:1000,height:700});tab.on('pageerror',e=>errors.push(e.message));await tab.goto(endpoint+'/fixture');await tab.waitForSelector('[data-lingua-ui]',{state:'attached'});
 const cdp=await ctx.newCDPSession(tab);
 async function root(){const {root}=await cdp.send('DOM.getDocument',{depth:-1,pierce:true});let found;
  function walk(n){if(n.attributes?.includes('data-lingua-ui')&&n.shadowRoots?.length){found=n.shadowRoots[0];return;}for(const c of [...(n.children||[]),...(n.shadowRoots||[])])if(!found)walk(c)}walk(root);return found?.nodeId;
 }
 async function get(selector){const r=await root();if(!r)return 0;const {nodeId}=await cdp.send('DOM.querySelector',{nodeId:r,selector});return nodeId;}
 async function clickShadow(selector){const n=await get(selector);if(!n)throw Error('missing '+selector);const {model}=await cdp.send('DOM.getBoxModel',{nodeId:n});const q=model.content;await tab.mouse.click((q[0]+q[4])/2,(q[1]+q[5])/2);}
 async function selectText(){
  await tab.evaluate(()=>{const r=document.createRange();r.selectNodeContents(document.querySelector('#selection'));const s=getSelection();s.removeAllRanges();s.addRange(r);document.querySelector('#selection').dispatchEvent(new PointerEvent('pointerup',{bubbles:true,button:0}));});
  await tab.waitForTimeout(350);
 }
 await selectText();
 check('actual extension selection trigger',!!await get('.bubble'));
 await clickShadow('.bubble button');await tab.waitForTimeout(600);
 const node=await get('.selection-card .text');let html='';if(node)html=(await cdp.send('DOM.getOuterHTML',{nodeId:node})).outerHTML;
 check('actual content card translation and dedicated target',html.includes('测试译文')&&requests.filter(r=>r.target==='ja').length>=2,html);
 check('source text visible',!!await get('.selection-original'));
 await tab.screenshot({path:join(evidence,'selection-browser-card.png')});
 await tab.keyboard.press('Escape');await tab.waitForTimeout(300);check('escape dismisses card',!(await get('.selection-card')));
 await sw.evaluate(async()=>{const {linguaPreferences:p}=await chrome.storage.local.get('linguaPreferences');p.config.selection=false;await chrome.storage.local.set({linguaPreferences:p});});
 await tab.waitForTimeout(400);const count=requests.length;await selectText();check('disabled selection does not send requests',!(await get('.bubble'))&&requests.length===count);
 await opt.goto('chrome-extension://'+id+'/index.html#selection');await opt.locator('#page h1').waitFor();await opt.waitForTimeout(350);check('direct selection settings entry',await opt.locator('#page h1').textContent()==='划词翻译');
 check('no page errors',errors.length===0,errors);
}catch(e){check('test completion',false,e.stack)}
finally{if(ctx)await ctx.close();await rm(profile,{recursive:true,force:true});await new Promise(r=>server.close(r));}
await writeFile(join(evidence,'selection-workspace-regression.json'),JSON.stringify({checks,requests,errors,fixture:'local controlled SSE; not production AI'},null,2));console.log(JSON.stringify({checks,requests,errors},null,2));if(checks.some(x=>!x.pass))process.exitCode=1;
