#[cfg(target_os = "macos")]
pub fn vision(bytes: &[u8], language: &str) -> Result<String, String> {
    use std::ffi::{c_char, CStr, CString};
    extern "C" {
        fn lingua_vision_ocr(bytes: *const u8, length: usize, language: *const c_char, error_out: *mut *mut c_char) -> *mut c_char;
        fn lingua_vision_free(value: *mut c_char);
    }
    let lang = CString::new(language).map_err(|_| "识别语言无效")?;
    let mut error = std::ptr::null_mut();
    // Vision owns all Objective-C objects inside an autoreleasepool.
    unsafe {
        let result = lingua_vision_ocr(bytes.as_ptr(), bytes.len(), lang.as_ptr(), &mut error);
        if result.is_null() {
            if error.is_null() { return Err("系统 OCR 失败".into()); }
            let message = CStr::from_ptr(error).to_string_lossy().into_owned();
            lingua_vision_free(error);
            return Err(message);
        }
        let text = CStr::from_ptr(result).to_string_lossy().trim().to_string();
        lingua_vision_free(result);
        Ok(text)
    }
}
