// Native quick translation: one popup, one cancellable request, explicit capture.
// The main WebView is not required to stay visible or process stream events.
use serde_json::{json,Value};
use std::{sync::{Mutex,atomic::{AtomicBool,Ordering}},time::Duration};
use tauri::{AppHandle,Manager,WebviewWindow,WebviewWindowBuilder,WebviewUrl,PhysicalPosition,PhysicalSize,State};
use tauri_plugin_global_shortcut::{GlobalShortcutExt,ShortcutState};
use tokio_util::sync::CancellationToken;

const HOTKEY:&str="Ctrl+Alt+Y";
#[derive(Clone)]
struct Config {
    enabled:bool, endpoint:String,key:String,target:String,original:bool,font:u64,
    motion:String,theme:String,max:usize,timeout:u64,copy:bool,glossary:Value,position:String,
}
impl Default for Config {
    fn default()->Self{Self{enabled:false,endpoint:"http://127.0.0.1:9527".into(),key:String::new(),target:"zh-Hans".into(),original:true,font:14,motion:"system".into(),theme:"system".into(),max:5000,timeout:60,copy:false,glossary:json!([]),position:"自动避让".into()}}
}
#[derive(Default)]
struct Inner {
    config:Config, revision:u64, status:String, source:String, output:String,
    message:String, visible:bool, presented:u64, token:Option<CancellationToken>,
    registered:bool, shortcut_error:String, window_error:String, display:Config, transfer:Option<Value>,
}
#[derive(Default)]
pub struct Quick{
    inner:Mutex<Inner>,
    register_gate:tokio::sync::Mutex<()>,
    capturing:AtomicBool,
}
fn popup(app:&AppHandle)->Option<WebviewWindow>{app.get_webview_window("quick")}
fn notify(app:&AppHandle){if let Some(w)=popup(app){let _=w.eval("window.LinguaQuick?.refresh()");}}
fn main_only(w:&WebviewWindow)->Result<(),String>{if w.label()=="main"{Ok(())}else{Err("此操作仅允许主工作台执行".into())}}
fn popup_only(w:&WebviewWindow)->Result<(),String>{if w.label()=="quick"{Ok(())}else{Err("此操作仅允许翻译浮窗执行".into())}}
fn active(i:&Inner,rev:u64)->bool{i.revision==rev&&i.visible&&!i.token.as_ref().is_some_and(CancellationToken::is_cancelled)}
fn cancel(i:&mut Inner){if let Some(t)=i.token.take(){t.cancel();}}
fn text(v:&Value,k:&str,default:&str)->String{v[k].as_str().unwrap_or(default).to_owned()}
fn flag(v:&Value,k:&str,default:bool)->bool{v[k].as_bool().unwrap_or(default)}
fn clamp(v:&Value,k:&str,default:u64,min:u64,max:u64)->u64{v[k].as_u64().unwrap_or(default).clamp(min,max)}

pub fn install(app:&AppHandle){
    let q=app.state::<Quick>();
    // Lazy/optional initialization: unavailable Wayland or an OS hotkey manager
    // failure must never prevent the ordinary translation workbench from starting.
    let plugin=tauri_plugin_global_shortcut::Builder::new().with_handler(|app,_,event|{
        if event.state()==ShortcutState::Pressed {
            let app=app.clone();
            tauri::async_runtime::spawn(async move{let _=capture(app,false).await;});
        }
    }).build();
    let available=crate::native_selection::permission();
    if available=="wayland"||available=="unavailable"{
        q.inner.lock().unwrap().shortcut_error="当前会话不支持系统级快捷键，请使用剪贴板翻译。".into();
    }else if let Err(e)=app.plugin(plugin){
        q.inner.lock().unwrap().shortcut_error=format!("系统快捷键服务不可用：{e}");
    }
    match WebviewWindowBuilder::new(app,"quick",WebviewUrl::App("quick.html".into()))
        .title("Lingua · 划词翻译").inner_size(420.,355.).min_inner_size(320.,220.)
        .visible(false).focused(false).resizable(true).decorations(true).always_on_top(true).skip_taskbar(true).build() {
        Ok(w)=>{
            crate::window_corners::install(&w);
            let app=app.clone();
            w.on_window_event(move|e|if let tauri::WindowEvent::CloseRequested{api,..}=e{
                api.prevent_close();hide(&app);
            });
        }
        Err(e)=>q.inner.lock().unwrap().window_error=format!("浮窗初始化失败：{e}"),
    }
    if let Some(w)=app.get_webview_window("main"){
        let app=app.clone();
        w.on_window_event(move|e|if let tauri::WindowEvent::CloseRequested{..}=e{
            hide(&app);app.exit(0);
        });
    }
}
fn status(i:&Inner)->Value{
    json!({"permission":crate::native_selection::permission(),"registered":i.registered,
        "shortcut":"Ctrl+Alt+Y","shortcutError":i.shortcut_error,"windowError":i.window_error})
}
#[tauri::command]
pub fn quick_capabilities(state:State<'_,Quick>)->Value{status(&state.inner.lock().unwrap())}
#[tauri::command]
pub fn quick_permission(window:WebviewWindow)->Result<(),String>{main_only(&window)?;crate::native_selection::request_permission();Ok(())}
#[tauri::command]
pub async fn quick_configure(window:WebviewWindow,app:AppHandle,state:State<'_,Quick>,endpoint:String,key:String,config:Value)->Result<Value,String>{
    main_only(&window)?;crate::endpoint(&endpoint,"stream")?;
    if key.len()>8192||key.chars().any(char::is_control){return Err("密钥格式无效".into());}
    let target=text(&config,"target","zh-Hans");
    let target=if ["zh-Hans","zh-Hant","en","ja","ko","fr","de","es","ru"].contains(&target.as_str()){target}else{"zh-Hans".into()};
    let c=Config{enabled:flag(&config,"enabled",true),endpoint,key,target,original:flag(&config,"original",true),
        font:clamp(&config,"font",14,12,20),motion:text(&config,"motion","system"),theme:text(&config,"theme","system"),
        max:clamp(&config,"max",5000,100,20000) as usize,timeout:clamp(&config,"timeout",60,5,300),
        copy:flag(&config,"copy",false),glossary:config["glossary"].as_array().map(|a|json!(a.iter().take(100).filter(|x|x["source"].as_str().is_some_and(|s|s.len()<=1000)&&x["target"].as_str().is_some_and(|s|s.len()<=1000)).collect::<Vec<_>>())).unwrap_or(json!([])),
        position:text(&config,"position","自动避让")};
    let enabled=c.enabled;
    let _gate=state.register_gate.lock().await;
    let registered={let mut i=state.inner.lock().unwrap();i.config=c;i.registered};
    // Registration is performed outside the state lock and on the manager's
    // main-thread dispatcher. Reconfiguration cannot deadlock a shortcut event.
    if app.try_state::<tauri_plugin_global_shortcut::GlobalShortcut<tauri::Wry>>().is_some()&&enabled!=registered {
        let result=if enabled{app.global_shortcut().register(HOTKEY)}else{app.global_shortcut().unregister(HOTKEY)};
        let mut i=state.inner.lock().unwrap();
        match result{Ok(())=>{i.registered=enabled;i.shortcut_error.clear();},Err(e)=>i.shortcut_error=format!("快捷键注册冲突或不可用：{e}")}
    }
    if !enabled{hide(&app);}
    let i=state.inner.lock().unwrap();Ok(status(&i))
}
fn place(app:&AppHandle,c:&Config){
    let Some(w)=popup(app) else{return;};
    let Ok(p)=w.cursor_position() else{return;};
    let Ok(Some(m))=w.monitor_from_point(p.x,p.y) else{return;};
    let area=m.work_area();let scale=m.scale_factor();
    let size=w.outer_size().unwrap_or(PhysicalSize::new((420.*scale) as u32,(390.*scale) as u32));
    let left=i64::from(area.position.x);let top=i64::from(area.position.y);
    let right=(left+i64::from(area.size.width)-i64::from(size.width)).max(left);
    let bottom=(top+i64::from(area.size.height)-i64::from(size.height)).max(top);
    let gap=(12.*scale) as i64;let y=p.y as i64;
    let upper=y-i64::from(size.height)-gap;let lower=y+gap;
    let prefer_above=c.position=="优先上方"||c.position=="自动避让"&&lower>bottom;
    let candidate=if prefer_above&&upper>=top{upper}else if lower<=bottom{lower}else{upper};
    let _=w.set_position(PhysicalPosition::new((p.x as i64+gap).clamp(left,right) as i32,candidate.clamp(top,bottom) as i32));
}
fn begin(app:&AppHandle,source:String)->Result<(u64,Config,CancellationToken),String>{
    let state=app.state::<Quick>();
    let mut i=state.inner.lock().unwrap();
    if !i.config.enabled{return Err("划词翻译已停用".into());}
    if !i.window_error.is_empty(){return Err(i.window_error.clone());}
    cancel(&mut i);i.revision=i.revision.wrapping_add(1);i.source=source;i.output.clear();i.message.clear();
    i.visible=true;i.presented=0;i.status="loading".into();i.display=i.config.clone();
    let token=CancellationToken::new();i.token=Some(token.clone());
    Ok((i.revision,i.config.clone(),token))
}
fn show(app:&AppHandle,rev:u64,c:&Config){
    let app2=app.clone();let config=c.clone();
    let _=app.run_on_main_thread(move||{if is_current(&app2,rev){place(&app2,&config);notify(&app2);}});
    // A presentation acknowledgement must come from the rendered popup.
    // If the WebView fails to respond, fail closed rather than reveal a blank
    // native window. The next explicit action can retry the same popup.
    let app=app.clone();tauri::async_runtime::spawn(async move{
        tokio::time::sleep(Duration::from_secs(4)).await;
        let failed={let state=app.state::<Quick>();let i=state.inner.lock().unwrap();i.visible&&i.revision==rev&&i.presented!=rev};
        if failed{
            hide_at(&app,Some(rev));
            if let Some(main)=app.get_webview_window("main"){
                let _=main.eval("window.LinguaRuntime?.quickUnavailable()");
                crate::focus_window(&main);
            }
        }
    });
}
fn finish_error(app:&AppHandle,rev:u64,error:String){
    let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();
    if active(&i,rev){i.status="error".into();i.message=error;i.token=None;}
    drop(i);notify(app);
}
async fn capture(app:AppHandle,clipboard:bool)->Result<(),String>{
    let state=app.state::<Quick>();
    if !state.inner.lock().unwrap().config.enabled{return Err("划词翻译已停用".into());}
    if !clipboard&&popup(&app).is_some_and(|w|w.is_focused().unwrap_or(false)){hide(&app);return Ok(());}
    if state.capturing.swap(true,Ordering::AcqRel){return Ok(());}
    let worker_app=app.clone();
    // Do not show/focus our window before the foreign application's selection
    // has been read. Blocking AX/UIA calls never run on the event loop.
    let job=tauri::async_runtime::spawn_blocking(move||{
        struct Guard(AppHandle);impl Drop for Guard{fn drop(&mut self){self.0.state::<Quick>().capturing.store(false,Ordering::Release);}}
        let _guard=Guard(worker_app);
        if clipboard{let mut c=arboard::Clipboard::new().map_err(|e|e.to_string())?;c.get_text().map_err(|_|"剪贴板没有可翻译的文本".into())}
        else{crate::native_selection::read()}
    });
    let result=match tokio::time::timeout(Duration::from_secs(3),job).await{
        Ok(Ok(r))=>r,Ok(Err(_))=>Err("选区读取失败".into()),Err(_)=>Err("读取选区超时；请尝试剪贴板翻译。".into())};
    match result{
        Ok(source)=>start(app,source).await,
        Err(error)=>{let (rev,c,_)=begin(&app,String::new())?;finish_error(&app,rev,error);show(&app,rev,&c);Ok(())}
    }
}
async fn start(app:AppHandle,source:String)->Result<(),String>{
    let source=source.trim().to_owned();
    let max=app.state::<Quick>().inner.lock().unwrap().config.max;
    let too_long=source.chars().count()>max;
    let (rev,c,token)=begin(&app,if too_long{String::new()}else{source.clone()})?;
    if source.is_empty()||too_long{
        finish_error(&app,rev,if source.is_empty(){"没有可翻译的选区".into()}else{format!("选区超过 {} 字符，请缩小选区。",c.max)});
        show(&app,rev,&c);return Ok(());
    }
    show(&app,rev,&c);
    tauri::async_runtime::spawn(run(app,rev,c,source,token));Ok(())
}
async fn run(app:AppHandle,rev:u64,c:Config,source:String,token:CancellationToken){
    let http=app.state::<crate::Runtime>().http.clone();
    let url=match crate::endpoint(&c.endpoint,"stream"){Ok(u)=>u,Err(e)=>{finish_error(&app,rev,e);return;}};
    let payload=json!({"text":source,"source":"auto","target":c.target,"targetPolicy":"explicit","operation":"selection","glossary":c.glossary});
    let mut done=false;let mut stream_error=None;
    let result=crate::run_stream(&http,url,&c.key,payload,|event|{
        let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();
        if !active(&i,rev){return Ok(());}
        match event["type"].as_str().unwrap_or(""){
            "start"=>i.status="streaming".into(),
            "delta"=>{let delta=event["content"].as_str().unwrap_or("");if i.output.len()+delta.len()>1_000_000{return Err("译文过长".into());}i.output.push_str(delta);i.status="streaming".into();}
            "done"=>{if let Some(t)=event["text"].as_str(){if t.len()>1_000_000{return Err("译文过长".into());}i.output=t.into();}done=true;}
            "error"=>{stream_error=Some(text(&event,"message","翻译失败"));}
            _=>{}
        }
        Ok(())
    },token.clone(),c.timeout).await;
    let error=stream_error.or_else(||result.err()).or_else(||if !done&&!token.is_cancelled(){Some("流式连接提前结束，可重试。".into())}else{None});
    let result_text={
        let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();if !active(&i,rev){return;}
        i.token=None;
        if let Some(e)=error{i.status="error".into();i.message=e;None}else{i.status="done".into();Some(i.output.clone())}
    };
    notify(&app);
    if c.copy{if let Some(t)=result_text{if !t.is_empty(){let app2=app.clone();let _=tauri::async_runtime::spawn_blocking(move||{
        // A superseded request must not overwrite the user's clipboard.
        let Ok(mut cb)=arboard::Clipboard::new()else{return;};
        let current={let state=app2.state::<Quick>();let i=state.inner.lock().unwrap();i.revision==rev&&i.visible&&i.status=="done"};
        if current{let _=cb.set_text(t);}
    }).await;}}}
}
#[tauri::command]
pub async fn quick_start(window:WebviewWindow,app:AppHandle)->Result<(),String>{main_only(&window)?;capture(app,true).await}
#[tauri::command]
pub async fn quick_preview(window:WebviewWindow,app:AppHandle,text:String)->Result<(),String>{
    main_only(&window)?;if text.len()>80_000{return Err("体验文本过长".into());}start(app,text).await
}
#[tauri::command]
pub fn quick_snapshot(window:WebviewWindow,state:State<'_,Quick>)->Result<Value,String>{
    popup_only(&window)?;let i=state.inner.lock().unwrap();
    Ok(json!({"revision":i.revision,"visible":i.visible,"status":i.status,"source":i.source,"output":i.output,"message":i.message,"target":i.display.target,"original":i.display.original,"font":i.display.font,"motion":i.config.motion,"theme":i.config.theme}))
}
#[tauri::command]
pub fn quick_present(window:WebviewWindow,state:State<'_,Quick>,revision:u64)->Result<(),String>{
    popup_only(&window)?;
    let show={let mut i=state.inner.lock().unwrap();if i.visible&&i.revision==revision&&i.presented!=revision{i.presented=revision;true}else{false}};
    if show{show_current(window.app_handle(),revision);}Ok(())
}
fn is_current(app:&AppHandle,rev:u64)->bool{
    let state=app.state::<Quick>();let i=state.inner.lock().unwrap();i.visible&&i.revision==rev
}
fn show_current(app:&AppHandle,rev:u64){
    let a=app.clone();let _=app.run_on_main_thread(move||{if is_current(&a,rev){if let Some(w)=popup(&a){let _=w.show();let _=w.set_focus();}}});
}
fn hide_at(app:&AppHandle,expected:Option<u64>){
    let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();
    if expected.is_some_and(|rev|rev!=i.revision){return;}
    cancel(&mut i);i.revision=i.revision.wrapping_add(1);let rev=i.revision;i.visible=false;i.source.clear();i.output.clear();i.message.clear();i.status.clear();drop(i);
    let a=app.clone();let _=app.run_on_main_thread(move||{
        let hidden={let state=a.state::<Quick>();let i=state.inner.lock().unwrap();i.revision==rev&&!i.visible};
        if hidden{if let Some(w)=popup(&a){let _=w.hide();notify(&a);}}
    });
}
fn hide(app:&AppHandle){hide_at(app,None);}
#[tauri::command]
pub fn quick_hide(window:WebviewWindow,app:AppHandle,revision:u64)->Result<(),String>{
    popup_only(&window)?;hide_at(&app,Some(revision));Ok(())
}
#[tauri::command]
pub fn quick_cancel(window:WebviewWindow,app:AppHandle,revision:u64)->Result<(),String>{
    popup_only(&window)?;let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();
    if i.revision==revision&&i.visible{cancel(&mut i);i.status="cancelled".into();i.message="已停止，保留已生成内容。".into();}
    drop(i);notify(&app);Ok(())
}
#[tauri::command]
pub async fn quick_retry(window:WebviewWindow,app:AppHandle,revision:u64)->Result<(),String>{
    popup_only(&window)?;let source={let state=app.state::<Quick>();let i=state.inner.lock().unwrap();if i.revision!=revision||!i.visible{return Ok(());}i.source.clone()};
    if source.is_empty(){return Err("请重新选中文字或复制后翻译。".into());}start(app,source).await
}
#[tauri::command]
pub fn quick_workbench(window:WebviewWindow,app:AppHandle,revision:u64)->Result<(),String>{
    popup_only(&window)?;
    let main=app.get_webview_window("main").ok_or("主工作台不可用")?;
    {let state=app.state::<Quick>();let mut i=state.inner.lock().unwrap();if i.revision!=revision||!i.visible{return Ok(());}
        i.transfer=Some(json!({"source":i.source,"output":i.output}));}
    main.eval("window.LinguaRuntime?.receiveQuick()").map_err(|e|e.to_string())?;
    hide_at(&app,Some(revision));crate::focus_window(&main);Ok(())
}
#[tauri::command]
pub fn quick_take_workbench(window:WebviewWindow,state:State<'_,Quick>)->Result<Option<Value>,String>{
    main_only(&window)?;Ok(state.inner.lock().unwrap().transfer.take())
}
