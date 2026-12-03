use std::ffi::c_void;
use tauri::WebviewWindow;

extern "C" {
    fn markdown_set_titlebar_regions(
        window: *mut c_void,
        regions: *const [f64; 4],
        count: usize,
        controls: *const [f64; 4],
        control_count: usize,
    );
}

#[tauri::command]
pub fn set_titlebar_regions(
    window: WebviewWindow,
    regions: Vec<[f64; 4]>,
    controls: Vec<[f64; 4]>,
) {
    let target = window.clone();
    let _ = window.run_on_main_thread(move || {
        if let Ok(native) = target.ns_window() {
            // AppKit copies these rectangles before the vectors go out of scope.
            unsafe {
                markdown_set_titlebar_regions(
                    native,
                    regions.as_ptr(),
                    regions.len(),
                    controls.as_ptr(),
                    controls.len(),
                );
            }
        }
    });
}
