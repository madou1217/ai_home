import os,subprocess,time,signal,json,tempfile,pathlib,re,threading,http.server,shlex,socket,urllib.request,urllib.error,sqlite3,uuid
d=pathlib.Path(__file__).resolve().parent
key='fixture-client-0123456789abcdef0123456789abcdef'
run_pattern=re.compile(r'ar_[0-9a-f]{32}')
records=[]
mode=''
class Handler(http.server.BaseHTTPRequestHandler):
 def log_message(self,*a):pass
 def send(self,doc,status=200):
  b=json.dumps(doc).encode();self.send_response(status);self.send_header('Content-Type','application/json');self.send_header('Content-Length',str(len(b)));self.end_headers();self.wfile.write(b)
 def sse(self,events,anthropic=False):
  b=''.join(('event: '+e['type']+'\n' if anthropic else '')+'data: '+json.dumps(e)+'\n\n' for e in events).encode()
  self.send_response(200);self.send_header('Content-Type','text/event-stream');self.send_header('Content-Length',str(len(b)));self.end_headers();self.wfile.write(b)
 def do_GET(self):
  self.send({'object':'list','data':[{'id':'gpt-5','object':'model'},{'id':'claude-sonnet-4-5','object':'model'}]})
 def do_POST(self):
  j=json.loads(self.rfile.read(int(self.headers.get('Content-Length','0'))) or b'{}')
  path=self.path.split('?')[0]
  if path=='/v1/claude-relay-leases':
   self.send({'data':{'transport':'native_oauth','account_ref':'acct_0123456789abcdef0123','token':'fixture-opaque-relay-token-0123456789'}},201);return
  if path not in ['/v1/responses','/v1/messages']:
   self.send({'error':{'message':'fixture unsupported','type':'invalid_request_error'}},404);return
  auth=self.headers.get('x-api-key')==key or self.headers.get('Authorization')=='Bearer '+key
  ids=self.headers.get_all('X-AIH-Agent-Run-Id') or []
  records.append({'case':mode,'path':path,'authenticated':auth,'runIDs':ids,'stream':bool(j.get('stream'))})
  if not auth:self.send({'error':{'message':'fixture invalid auth'}},401);return
  if path.endswith('/responses'):
   model=j.get('model','gpt-5')
   msg={'id':'msg_fixture_'+str(len(records)),'type':'message','status':'completed','role':'assistant','content':[{'type':'output_text','text':'LOCAL_DIAGNOSTIC_ONLY','annotations':[]}]}
   resp={'id':'resp_fixture_'+str(len(records)),'object':'response','created_at':int(time.time()),'status':'completed','model':model,'output':[msg],'usage':{'input_tokens':20,'output_tokens':5,'total_tokens':25,'input_tokens_details':{'cached_tokens':0},'output_tokens_details':{'reasoning_tokens':0}}}
   start=dict(resp,status='in_progress',output=[])
   if j.get('stream'):
    self.sse([{'type':'response.created','response':start},{'type':'response.output_item.added','output_index':0,'item':dict(msg,status='in_progress',content=[])},{'type':'response.content_part.added','item_id':msg['id'],'output_index':0,'content_index':0,'part':{'type':'output_text','text':'','annotations':[]}},{'type':'response.output_text.delta','item_id':msg['id'],'output_index':0,'content_index':0,'delta':'LOCAL_DIAGNOSTIC_ONLY'},{'type':'response.output_text.done','item_id':msg['id'],'output_index':0,'content_index':0,'text':'LOCAL_DIAGNOSTIC_ONLY'},{'type':'response.output_item.done','output_index':0,'item':msg},{'type':'response.completed','response':resp}])
   else:self.send(resp)
  else:
   msg={'id':'msg_fixture_'+str(len(records)),'type':'message','role':'assistant','model':j.get('model','claude-sonnet-4-5'),'content':[{'type':'text','text':'LOCAL_DIAGNOSTIC_ONLY'}],'stop_reason':'end_turn','stop_sequence':None,'usage':{'input_tokens':20,'output_tokens':5}}
   if j.get('stream'):
    self.sse([{'type':'message_start','message':dict(msg,content=[],stop_reason=None,usage={'input_tokens':20,'output_tokens':0})},{'type':'content_block_start','index':0,'content_block':{'type':'text','text':''}},{'type':'content_block_delta','index':0,'delta':{'type':'text_delta','text':'LOCAL_DIAGNOSTIC_ONLY'}},{'type':'content_block_stop','index':0},{'type':'message_delta','delta':{'stop_reason':'end_turn','stop_sequence':None},'usage':{'output_tokens':5}},{'type':'message_stop'}],True)
   else:self.send(msg)
server=http.server.ThreadingHTTPServer(('127.0.0.1',0),Handler)
threading.Thread(target=server.serve_forever,daemon=True).start()


def free():
 with socket.socket() as sock:sock.bind(('127.0.0.1',0));return sock.getsockname()[1]
def check(ok,label):
 assert ok,label
 print('PASS',label,flush=True)
binary=os.environ['AIH_FIXTURE_CODEX_BINARY']
try:
 with tempfile.TemporaryDirectory(prefix='aih-codex-resume-') as tmp:
  root=pathlib.Path(tmp).resolve();home=root/'home';home.mkdir();cfg=home/'.codex';cfg.mkdir();work=root/'work';work.mkdir();data=root/'data';data.mkdir()
  port=free();grpc=free();origin='http://127.0.0.1:'+str(port)
  mgmt='fixture-management-'+uuid.uuid4().hex
  env={'HOME':str(home),'AIH_HOST_HOME':str(home),'AIH_HOME_DIR':str(data),'CODEX_HOME':str(cfg),'AIH_CODEX_BINARY':binary,'PATH':'/opt/homebrew/bin:/Users/model/.local/bin:/usr/bin:/bin:/usr/sbin:/sbin','TERM':'dumb','AIH_NO_TMUX':'1','AIH_NO_PERSIST':'1','NO_PROXY':'127.0.0.1,localhost','DISABLE_TELEMETRY':'1','DISABLE_ERROR_REPORTING':'1','CLAUDE_CODE_DISABLE_NONESSENTIAL_TRAFFIC':'1','AIH_SERVER_MANAGEMENT_KEY':mgmt,'AIH_SERVER_API_KEY':key}
  check(env['HOME']==env['AIH_HOST_HOME'],'fixture HOME and AIH_HOST_HOME match')
  check(pathlib.Path(env['CODEX_HOME']).parent==pathlib.Path(env['HOME']),'fixture CODEX_HOME is inside isolated HOME')
  upstream='http://127.0.0.1:'+str(server.server_port)+'/v1'
  ref=subprocess.check_output([str(d/'seed'),str(data),upstream,str(port)],env=env,text=True).splitlines()[-1]
  assert re.fullmatch('acct_[a-f0-9]{20}',ref)
  hook=shlex.quote(str(d/'aih-server'))+' __provider-hook --aih-provider-session-hook --provider codex --event '
  (cfg/'hooks.json').write_text(json.dumps({'hooks':{e:[{'matcher':'startup|resume|clear|compact' if e=='SessionStart' else '', 'hooks':[{'type':'command','command':hook+e}]}] for e in ['SessionStart','UserPromptSubmit','Stop']}}))
  (cfg/'config.toml').write_text('[features]\nhooks = true\n')
  with (d/'server.log').open('w') as log:
   aih=subprocess.Popen([str(d/'aih-server'),'--host','127.0.0.1','--port',str(port),'--grpc-port',str(grpc),'--front-door','--web-dir',str(root)],env=env,stdout=log,stderr=log)
   def http(path,method='GET',token=mgmt,body=None):
    headers={'Authorization':'Bearer '+token} if token else {}
    if body is not None:headers['Content-Type']='application/json'
    req=urllib.request.Request(origin+path,method=method,headers=headers,data=json.dumps(body).encode() if body is not None else None)
    try:
     with urllib.request.urlopen(req,timeout=5) as r:return r.status,r.read()
    except urllib.error.HTTPError as e:return e.code,e.read()
   def lookup(run):
    c,b=http('/v1/management/usage/native-runs?run_id='+run)
    assert c==200,(c,b)
    j=json.loads(b);return j['run'],j['codex_turn_observations']
   def total(u):return sum(row['total_tokens'] for row in u['models'])
   def db(sql,args=()):
    c=sqlite3.connect('file:'+str(data/'aih.db')+'?mode=ro',uri=True,timeout=3)
    try:return c.execute(sql,args).fetchall()
    finally:c.close()
   def scan(pred):
    c,b=http('/v0/webui/management/usage/scan?provider=codex','POST');assert c==202,(c,b)
    for _ in range(100):
     if pred():return
     time.sleep(.2)
    raise AssertionError('scanner result not reached')
   try:
    for _ in range(100):
     assert aih.poll() is None,'isolated server exited'
     try:
      if http('/healthz',token=None)[0]==200:break
     except OSError:pass
     time.sleep(.25)
    else:raise AssertionError('health timeout')
    def launch(sid=None,trust=True):
     args=[str(d/'aih-go'),'codex','44','exec']
     if sid:args+=['resume',sid]
     args+=['--skip-git-repo-check','--enable','hooks']
     if trust:args+=['--dangerously-bypass-hook-trust']
     args+=['--json','--model','gpt-6.1-terra','-c','model_reasoning_effort="max"','Reply with LOCAL_DIAGNOSTIC_ONLY. Do not use tools.']
     p=subprocess.Popen(args,cwd=work,env=env,stdin=subprocess.DEVNULL,stdout=subprocess.PIPE,stderr=subprocess.PIPE,text=True,start_new_session=True)
     try:out,err=p.communicate(timeout=40)
     except subprocess.TimeoutExpired:os.killpg(p.pid,signal.SIGKILL);out,err=p.communicate()
     ids=re.findall(r'\[aih\] native run: (ar_[0-9a-f]{32})',err)
     print('CLI_EXIT',p.returncode,'markers',len(ids),'mock calls',len(records),flush=True)
     if not (p.returncode==0 and len(ids)==1 and 'LOCAL_DIAGNOSTIC_ONLY' in out):
      print('FIXTURE_STDERR',repr(err[-1200:]),flush=True);raise AssertionError('native launch failed')
     run=ids[0];r,u=lookup(run)
     check(r['launch']['account_ref']==ref and r['launch']['provider']=='codex','registered native launch')
     print('ASSOCIATIONS',len(r['sessions']),'CLAIMS',u['claimed_turns'],flush=True)
     roots=list((data/'run/auth-projections/codex').rglob('hooks.json'))
     assert len(roots)==1 and roots[0].resolve()==(cfg/'hooks.json').resolve(),'projected hook missing'
     print('PASS projected host hook exists',flush=True)
     print('HOOK_STDERR',repr(err[-1200:]),flush=True)

     if not trust:check(len(r['sessions'])==0 and u['claimed_turns']==0,'untrusted hook remains unexecuted')
     if len(r['sessions'])!=1:
      for line in out.splitlines():
       try:j=json.loads(line)
       except ValueError:continue
       if j.get('type')=='thread.started':return run,j['thread_id']
      raise AssertionError('session not observed')
     check(u['claimed_turns']==1,'real native turn hook claims exact session')
     return run,r['sessions'][0]
    print('FIXTURE_ONLY explicit hook trust option; no production trust state changes',flush=True)
    r1,s1=launch()
    print('first native session observed',flush=True)
    scan(lambda:total(lookup(r1)[1])==25)
    check(lookup(r1)[1]['observed_turns']==1,'first native turn matched 25 tokens')
    r2,s2=launch(s1)
    check(r1!=r2 and s1==s2,'real resume distinct runs same session')
    scan(lambda:total(lookup(r2)[1])==25)
    check(total(lookup(r1)[1])==25 and total(lookup(r2)[1])==25,'resume attributes only its new turn')
    check(db("SELECT SUM(total_tokens) FROM model_usage_records WHERE provider='codex' AND source_kind='session_jsonl'")==[(50,)],'ordinary session total 50')
    check(db("SELECT COUNT(*) FROM usage_ledger")==[(0,)],'gateway ledger untouched')
    check(all(x['authenticated'] and not x['runIDs'] for x in records),'upstream auth unchanged')
    # A normal launch must not silently grant trust to the projected definition.
    r3,s3=launch(trust=False)
    check(r3 not in (r1,r2) and s3!=s1,'normal untrusted run has separate session')
    check(lookup(r3)[1]['claimed_turns']==0,'no fabricated claims for untrusted run')
    roots=list((data/'run/auth-projections/codex').rglob('hooks.json'));assert len(roots)==1
    projected=roots[0];host=cfg/'hooks.json'
    original=host.read_bytes()
    check(projected.is_symlink() and projected.resolve()==host.resolve(),'existing managed link preserved')
    # All following mutations are confined to task-owned synthetic HOME.
    projected.unlink()
    private=b'{"hooks":{}}\n';projected.write_bytes(private)
    def help_launch():
     proc=subprocess.run([str(d/'aih-go'),'codex','44','--help'],cwd=work,env=env,stdin=subprocess.DEVNULL,capture_output=True,text=True,timeout=15)
     check(proc.returncode==0,'actual help launch')
    help_launch()
    check(not projected.is_symlink() and projected.read_bytes()==private and host.read_bytes()==original,'existing account-local hooks preserved byte for byte')
    projected.unlink()
    help_launch()
    check(projected.is_symlink() and projected.resolve()==host.resolve(),'missing account file safely linked')
    host.unlink()
    help_launch()
    check(not projected.exists() and not projected.is_symlink() and not host.exists(),'host uninstall removes only managed dangling link')
    projected.write_bytes(private)
    help_launch()
    check(projected.read_bytes()==private and not host.exists(),'no migration of account-local hooks into absent host config')
    print('CODEX_PROJECTION_AND_RESUME_OK',flush=True)
   finally:
    aih.terminate()
    try:aih.wait(timeout=10)
    except subprocess.TimeoutExpired:aih.kill();aih.wait()
finally:server.shutdown();server.server_close()
