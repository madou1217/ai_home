// Window geometry only. Never replace native caption buttons or process their input.
use tauri::WebviewWindow;

#[cfg(not(target_os = "windows"))]
pub fn install(_window: &WebviewWindow) {
    // AppKit and GTK/Mutter own the native window's outline.
    // The shared rounded client surface is the fallback for square WM decorations.
}

#[cfg(target_os = "windows")]
pub fn install(window: &WebviewWindow) {
    use std::{ffi::c_void, mem::size_of, sync::Mutex};
    type Handle = *mut c_void;
    #[repr(C)]
    struct Rect { left: i32, top: i32, right: i32, bottom: i32 }
    #[link(name = "dwmapi")]
    extern "system" {
        fn DwmSetWindowAttribute(hwnd: Handle, attr: u32, value: *const c_void, len: u32) -> i32;
    }
    #[link(name = "user32")]
    extern "system" {
        fn GetWindowRect(hwnd: Handle, rect: *mut Rect) -> i32;
        fn GetDpiForWindow(hwnd: Handle) -> u32;
        fn IsZoomed(hwnd: Handle) -> i32;
        fn IsIconic(hwnd: Handle) -> i32;
        fn SetWindowRgn(hwnd: Handle, region: Handle, redraw: i32) -> i32;
    }
    #[link(name = "gdi32")]
    extern "system" {
        fn CreateRoundRectRgn(left: i32, top: i32, right: i32, bottom: i32, width: i32, height: i32) -> Handle;
        fn DeleteObject(object: Handle) -> i32;
    }

    let Ok(hwnd) = window.hwnd() else { return; };
    let hwnd = hwnd.0 as Handle;
    // Same documented DWM preference used by Lumen on Windows 11.
    let preference: u32 = 2; // DWMWCP_ROUND
    if unsafe { DwmSetWindowAttribute(hwnd, 33, (&preference as *const u32).cast(), size_of::<u32>() as u32) } >= 0 {
        return;
    }

    // Windows 10 does not support DWMWA_WINDOW_CORNER_PREFERENCE.
    // Clip only the outer geometry; the OS still paints and operates its caption.
    // No subclassing, hit-test override, synthetic buttons or nonclient messages.
    let last = Mutex::new(None::<(i32,i32,i32,bool)>);
    let apply = move |win: &WebviewWindow| {
        let Ok(hwnd) = win.hwnd() else { return; };
        let hwnd = hwnd.0 as Handle;
        unsafe {
            if IsIconic(hwnd) != 0 { return; }
            let mut r = Rect { left:0, top:0, right:0, bottom:0 };
            if GetWindowRect(hwnd, &mut r) == 0 { return; }
            let (w,h) = (r.right-r.left,r.bottom-r.top);
            if w < 100 || h < 100 { return; }
            let dpi = GetDpiForWindow(hwnd).max(96);
            let diameter = ((24 * dpi + 48)/96) as i32;
            let maximized = IsZoomed(hwnd) != 0 || win.is_fullscreen().unwrap_or(false);
            let state = (w,h,diameter,maximized);
            // Drop the lock before Win32 calls, which may dispatch synchronous messages.
            {
                let Ok(mut previous) = last.lock() else { return; };
                if *previous == Some(state) { return; }
                *previous = Some(state);
            }
            if maximized {
                SetWindowRgn(hwnd, std::ptr::null_mut(), 1);
            } else {
                let region = CreateRoundRectRgn(0,0,w+1,h+1,diameter,diameter);
                if !region.is_null() && SetWindowRgn(hwnd,region,1) == 0 {
                    DeleteObject(region);
                }
                // On success Windows owns the region.
            }
        }
    };
    apply(window);
    let win = window.clone();
    window.on_window_event(move |event| {
        if matches!(event, tauri::WindowEvent::Resized(_) | tauri::WindowEvent::ScaleFactorChanged{..}) {
            apply(&win);
        }
    });
}
