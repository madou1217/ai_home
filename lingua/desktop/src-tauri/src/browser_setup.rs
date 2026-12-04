// Browser-managed installation only. No profile edits, browser flags, or policies.
use serde_json::{json, Value};
use std::{path::{Path, PathBuf}, process::Command, fs};

const IDS: &[&str] = &["chrome","edge","firefox"];
fn executable(id: &str) -> Option<PathBuf> {
    if !IDS.contains(&id) {return None;}
    #[cfg(target_os="macos")]
    {
        let app=match id {"chrome"=>"Google Chrome.app","edge"=>"Microsoft Edge.app",_=>"Firefox.app"};
        let candidates=[PathBuf::from("/Applications").join(app),dirs::home_dir()?.join("Applications").join(app)];
        return candidates.into_iter().find(|p|p.is_dir());
    }
    #[cfg(target_os="windows")]
    {
        let rel=match id {"chrome"=>r"Google\Chrome\Application\chrome.exe","edge"=>r"Microsoft\Edge\Application\msedge.exe",_=>r"Mozilla Firefox\firefox.exe"};
        return ["ProgramFiles","ProgramFiles(x86)","LOCALAPPDATA"].iter().filter_map(|k|std::env::var_os(k)).map(|p|PathBuf::from(p).join(rel)).find(|p|p.is_file());
    }
    #[cfg(target_os="linux")]
    {
        let names:&[&str]=match id {"chrome"=>&["google-chrome","google-chrome-stable","chromium","chromium-browser"],"edge"=>&["microsoft-edge","microsoft-edge-stable"],_=>&["firefox"]};
        return std::env::split_paths(&std::env::var_os("PATH")?).flat_map(|p|names.iter().map(move|n|p.join(n))).find(|p|p.is_file());
    }
}
#[tauri::command]
pub fn browser_inventory()->Vec<Value>{
    IDS.iter().map(|id|json!({"id":id,"installed":executable(id).is_some()})).collect()
}
macro_rules! files {
    ($folder:literal; $($name:literal),+ $(,)?) => {{ const ASSETS: &[(&str, &[u8])] = &[$(($name,include_bytes!(concat!("../../../dist/",$folder,"/",$name)))),+]; ASSETS }};
}
fn assets(firefox:bool)-> &'static [(&'static str,&'static [u8])] {
    if firefox {
        files!("firefox";"actions.js","background.js","content.js","controls.css","typography.css","design-tokens.css","build-info.json","font-ready.js","fonts/Inter.woff2","fonts/NotoSansSC.woff2","fonts/Inter-OFL.txt","fonts/NotoSansSC-OFL.txt","icon.png","index.html","sse-core.js","inference.js","interaction.css","manifest.json","popup.css","popup.html","popup.js","runtime.js","image-inbox.js","shortcuts.js","select.js","selection-ui.js","selection-adapter.js","page-translation.js","studio.css","studio.js","transport.js","workspace.css","workspace.js")
    } else {
        files!("extension";"actions.js","background.js","content.js","controls.css","typography.css","design-tokens.css","build-info.json","font-ready.js","fonts/Inter.woff2","fonts/NotoSansSC.woff2","fonts/Inter-OFL.txt","fonts/NotoSansSC-OFL.txt","icon.png","index.html","sse-core.js","inference.js","interaction.css","manifest.json","popup.css","popup.html","popup.js","runtime.js","image-inbox.js","shortcuts.js","select.js","selection-ui.js","selection-adapter.js","page-translation.js","studio.css","studio.js","transport.js","workspace.css","workspace.js")
    }
}
fn open_folder(path:&Path)->std::io::Result<()>{
    #[cfg(target_os="macos")] let mut c=Command::new("open");
    #[cfg(target_os="windows")] let mut c=Command::new("explorer.exe");
    #[cfg(target_os="linux")] let mut c=Command::new("xdg-open");
    c.arg(path).spawn().map(|_|())
}
fn open_manager(path:&Path,id:&str)->std::io::Result<()>{
    let url=match id {"chrome"=>"chrome://extensions/","edge"=>"edge://extensions/",_=>"about:debugging#/runtime/this-firefox"};
    #[cfg(target_os="macos")]
    {Command::new("open").arg("-a").arg(path).arg(url).spawn().map(|_|())}
    #[cfg(not(target_os="macos"))]
    {Command::new(path).arg(url).spawn().map(|_|())}
}
fn extract(path:&Path,firefox:bool)->Result<(),String>{
    fs::create_dir_all(path).map_err(|e|e.to_string())?;
    // Keep the unpacked directory stable across releases so Chromium keeps
    // the same extension identity. Refuse downgrades and replace manifest last.
    if let Ok(old) = fs::read(path.join("manifest.json")) {
        if let Ok(old) = serde_json::from_slice::<Value>(&old) {
            if let Some(version) = old["version"].as_str().and_then(|v| semver::Version::parse(v).ok()) {
                if version > semver::Version::parse(env!("CARGO_PKG_VERSION")).unwrap() {
                    return Err("安装目录中已有更新版本，不允许降级覆盖".into());
                }
            }
        }
    }
    let mut entries=assets(firefox).to_vec();
    entries.sort_by_key(|(name,_)|*name=="manifest.json");
    for (name,bytes) in &entries {
        let file=path.join(name);
        if fs::read(&file).ok().as_deref()==Some(*bytes){continue;}
        let parent=file.parent().ok_or("扩展资源路径无效")?;
        fs::create_dir_all(parent).map_err(|e|e.to_string())?;
        let tmp=tempfile::NamedTempFile::new_in(parent).map_err(|e|e.to_string())?;
        fs::write(tmp.path(),bytes).map_err(|e|e.to_string())?;
        tmp.persist(&file).map_err(|e|e.to_string())?;
    }
    Ok(())
}
#[tauri::command]
pub fn prepare_browser_extension(browser:String)->Result<Value,String>{
    let exe=executable(&browser).ok_or("未检测到所选浏览器")?;
    let path=dirs::data_local_dir().ok_or("无法获取应用数据目录")?.join("com.aihome.lingua").join("browser-extension").join(if browser=="firefox"{"firefox"}else{"chromium"});
    extract(&path,browser=="firefox")?;
    let manager=open_manager(&exe,&browser).is_ok();
    let folder=open_folder(&path).is_ok();
    let instruction=if browser=="firefox"{"在 Firefox 调试页选择「临时载入附加组件」，选择 manifest.json；重启后需重新加载。"}else{"首次安装：启用开发者模式，选择「加载已解压的扩展程序」并选择此目录。已安装时：点击扩展的重新加载按钮。"};
    Ok(json!({"path":path,"message":format!("安装包已准备。{}{}{}",if manager{"已请求打开浏览器管理页。"}else{"请手动打开浏览器扩展管理页。"},if folder{"已请求打开安装目录。"}else{""},instruction),"managerRequested":manager,"folderRequested":folder}))
}
#[cfg(test)]
mod tests{
 use super::*;
 #[test]fn both_packages_are_complete(){
  let dir=tempfile::tempdir().unwrap();
  for firefox in [false,true]{
   let p=dir.path().join(if firefox{"ff"}else{"chromium"});extract(&p,firefox).unwrap();
   let manifest:Value=serde_json::from_slice(&fs::read(p.join("manifest.json")).unwrap()).unwrap();
   assert_eq!(manifest["version"],env!("CARGO_PKG_VERSION"));
   assert!(p.join("workspace.js").is_file()&&p.join("content.js").is_file());
   assert_eq!(manifest["browser_specific_settings"].is_object(),firefox);
   extract(&p,firefox).unwrap();
  }
 }
}
