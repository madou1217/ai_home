use std::{
    ffi::OsString,
    os::windows::ffi::OsStringExt,
    path::{Path, PathBuf},
};
use windows::{
    core::{Interface, HSTRING},
    Win32::{
        System::Com::{
            CoCreateInstance, CoInitializeEx, CoUninitialize, IPersistFile, CLSCTX_INPROC_SERVER,
            COINIT_APARTMENTTHREADED, STGM_READ,
        },
        UI::Shell::{IShellLinkW, ShellLink, SLGP_RAWPATH},
    },
};

fn with_link<T: Send + 'static>(
    operation: impl FnOnce(&IShellLinkW, &IPersistFile) -> Result<T, String> + Send + 'static,
) -> Result<T, String> {
    // The async Tauri worker may have a different COM apartment. Keep the shell
    // interfaces and every reference to them on a dedicated STA.
    std::thread::spawn(move || unsafe {
        CoInitializeEx(None, COINIT_APARTMENTTHREADED)
            .ok()
            .map_err(|e| e.to_string())?;
        let work = || {
            let link: IShellLinkW = CoCreateInstance(&ShellLink, None, CLSCTX_INPROC_SERVER)
                .map_err(|e| e.to_string())?;
            let file: IPersistFile = link.cast().map_err(|e| e.to_string())?;
            operation(&link, &file)
        };
        let result = work();
        CoUninitialize();
        result
    })
    .join()
    .map_err(|_| "Windows 快捷方式操作失败".to_owned())?
}

pub fn save(original: &Path, destination: &Path) -> Result<(), String> {
    let parent = destination.parent().ok_or("快捷方式缺少目录")?;
    let temp = tempfile::Builder::new()
        .suffix(".lnk")
        .tempfile_in(parent)
        .map_err(|e| e.to_string())?;
    let output = HSTRING::from(dunce::simplified(temp.path()).as_os_str());
    let target = HSTRING::from(dunce::simplified(original).as_os_str());
    with_link(move |link, file| unsafe {
        link.SetPath(&target).map_err(|e| e.to_string())?;
        file.Save(&output, true).map_err(|e| e.to_string())
    })?;
    temp.as_file().sync_all().map_err(|e| e.to_string())?;
    temp.persist_noclobber(destination)
        .map_err(|e| format!("无法创建 {}：{}", destination.display(), e.error))?;
    Ok(())
}

pub fn target(shortcut: &Path) -> Result<PathBuf, String> {
    let source = HSTRING::from(dunce::simplified(shortcut).as_os_str());
    with_link(move |link, file| unsafe {
        file.Load(&source, STGM_READ).map_err(|e| e.to_string())?;
        let mut path = vec![0u16; 32768];
        link.GetPath(&mut path, std::ptr::null_mut(), SLGP_RAWPATH.0 as u32)
            .map_err(|e| e.to_string())?;
        let len = path.iter().position(|c| *c == 0).unwrap_or(path.len());
        let target = PathBuf::from(OsString::from_wide(&path[..len]));
        if !target.is_absolute() || !crate::documents::is_markdown(&target) {
            return Err("快捷方式必须指向 Markdown 文件".into());
        }
        Ok(target)
    })
}
