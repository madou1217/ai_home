use std::path::Path;
use windows::{core::{HSTRING,Result}, Globalization::Language, Graphics::Imaging::BitmapDecoder,
    Media::Ocr::OcrEngine, Storage::{FileAccessMode,StorageFile}};

pub fn recognize(path: &Path, language: &str) -> Result<String> {
    let image = StorageFile::GetFileFromPathAsync(&HSTRING::from(path.as_os_str()))?.join()?;
    let stream = image.OpenAsync(FileAccessMode::Read)?.join()?;
    let decoder = BitmapDecoder::CreateAsync(&stream)?.join()?;
    let bitmap = decoder.GetSoftwareBitmapAsync()?.join()?;
    let tag = match language {
        "简体中文" => Some("zh-Hans"), "繁體中文" => Some("zh-Hant"),
        "English" => Some("en-US"), "日本語" => Some("ja"), "한국어" => Some("ko"), _ => None,
    };
    let engine = match tag {
        Some(tag) => OcrEngine::TryCreateFromLanguage(&Language::CreateLanguage(&HSTRING::from(tag))?)?,
        None => OcrEngine::TryCreateFromUserProfileLanguages()?,
    };
    let recognized = engine.RecognizeAsync(&bitmap)?.join()?;
    let mut lines = Vec::new();
    for line in recognized.Lines()? { lines.push(line.Text()?.to_string()); }
    Ok(lines.join("\n"))
}
