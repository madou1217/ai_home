// User-initiated selection; no passive surveillance or clipboard modification.
#[cfg(any(target_os="macos",target_os="windows"))]
use std::ffi::{c_char,CStr};
#[cfg(any(target_os="macos",target_os="windows"))]
extern "C" {fn lingua_selection_free(p:*mut c_char);}
#[cfg(target_os="macos")]
extern "C" {
    fn lingua_ax_trusted()->i32;
    fn lingua_ax_request();
    fn lingua_ax_selection(error:*mut *mut c_char)->*mut c_char;
}
#[cfg(target_os="windows")]
extern "C" {fn lingua_uia_selection(error:*mut *mut c_char)->*mut c_char;}

pub fn permission()-> &'static str {
    #[cfg(target_os="macos")]
    {if unsafe{lingua_ax_trusted()}!=0 {"granted"}else{"required"}}
    #[cfg(target_os="windows")]
    {"available"}
    #[cfg(target_os="linux")]
    {if std::env::var_os("WAYLAND_DISPLAY").is_some(){"wayland"}else if std::env::var_os("DISPLAY").is_some(){"x11"}else{"unavailable"}}
}
pub fn request_permission(){
    #[cfg(target_os="macos")]
    unsafe{lingua_ax_request();}
}
pub fn read()->Result<String,String>{
    #[cfg(any(target_os="macos",target_os="windows"))]
    unsafe {
        let mut error=std::ptr::null_mut();
        #[cfg(target_os="macos")] let p=lingua_ax_selection(&mut error);
        #[cfg(target_os="windows")] let p=lingua_uia_selection(&mut error);
        let convert=|p:*mut c_char| {let s=CStr::from_ptr(p).to_string_lossy().into_owned();lingua_selection_free(p);s};
        if p.is_null(){Err(if error.is_null(){"无法读取选区".into()}else{convert(error)})}else{Ok(convert(p))}
    }
    #[cfg(target_os="linux")]
    {
        if permission()!="x11"{return Err("Wayland 或当前会话不支持全局选区读取，请使用剪贴板翻译。".into());}
        use arboard::{GetExtLinux,LinuxClipboardKind};
        let mut clipboard=arboard::Clipboard::new().map_err(|e|e.to_string())?;
        clipboard.get().clipboard(LinuxClipboardKind::Primary).text().map_err(|_|"没有可用的 X11 主选区，请复制后重试。".into())
    }
}
