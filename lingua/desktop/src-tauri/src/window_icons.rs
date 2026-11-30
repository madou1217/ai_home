// Native icons only. The OS still owns the caption and taskbar.
use tauri::WebviewWindow;

#[cfg(target_os="macos")]
pub fn install(_window:&WebviewWindow) {}

#[cfg(target_os="linux")]
pub fn install(window:&WebviewWindow) {
    use gtk::{prelude::*,gdk_pixbuf::PixbufLoader};
    let Ok(w)=window.gtk_window() else{return;};
    let assets:&[&[u8]]=&[
        include_bytes!("../icons/16x16.png"),include_bytes!("../icons/24x24.png"),
        include_bytes!("../icons/32x32.png"),include_bytes!("../icons/48x48.png"),
        include_bytes!("../icons/64x64.png"),include_bytes!("../icons/128x128.png"),
        include_bytes!("../icons/256x256.png"),include_bytes!("../icons/512x512.png"),
    ];
    let icons=assets.iter().filter_map(|bytes|{
        let loader=PixbufLoader::new();
        loader.write(bytes).ok()?;loader.close().ok()?;loader.pixbuf()
    }).collect::<Vec<_>>();
    if !icons.is_empty(){w.set_icon_list(&icons);}
}

#[cfg(target_os="windows")]
pub fn install(window:&WebviewWindow) {
    use std::{ffi::c_void,sync::Mutex};
    type Handle=*mut c_void;
    #[link(name="kernel32")]
    extern "system" {fn GetModuleHandleW(name:*const u16)->Handle;}
    #[link(name="user32")]
    extern "system" {
        fn LoadImageW(module:Handle,name:*const u16,kind:u32,cx:i32,cy:i32,flags:u32)->Handle;
        fn GetDpiForWindow(hwnd:Handle)->u32;
        fn GetSystemMetricsForDpi(index:i32,dpi:u32)->i32;
        fn SendMessageW(hwnd:Handle,msg:u32,w:usize,l:isize)->isize;
        fn DestroyIcon(icon:Handle)->i32;
    }
    fn apply(window:&WebviewWindow,owned:&Mutex<[isize;2]>){
        let Ok(hwnd)=window.hwnd() else{return;};
        let hwnd=hwnd.0 as Handle;
        unsafe {
            let module=GetModuleHandleW(std::ptr::null());
            if module.is_null(){return;}
            let dpi=GetDpiForWindow(hwnd).max(96);
            // Tauri generated RT_GROUP_ICON ID. Use owned, size-specific
            // HICONs: LR_SHARED can reuse a previously cached resource size.
            for (kind,x,y) in [(0,49,50),(1,11,12)]{
                let icon=LoadImageW(module,32512usize as *const u16,1,
                    GetSystemMetricsForDpi(x,dpi),GetSystemMetricsForDpi(y,dpi),0);
                if !icon.is_null(){
                    SendMessageW(hwnd,0x0080,kind,icon as isize);
                    if let Ok(mut current)=owned.lock(){
                        let previous=std::mem::replace(&mut current[kind],icon as isize);
                        if previous!=0{DestroyIcon(previous as Handle);}
                    }
                }
            }
        }
    }
    let owned=Mutex::new([0isize;2]);
    apply(window,&owned);
    let win=window.clone();
    window.on_window_event(move |event|match event{
        tauri::WindowEvent::ScaleFactorChanged{..}=>apply(&win,&owned),
        tauri::WindowEvent::Destroyed=>if let Ok(mut current)=owned.lock(){
            for icon in current.iter_mut(){if *icon!=0{unsafe{DestroyIcon(*icon as Handle);}*icon=0;}}
        },
        _=>{}
    });
}
