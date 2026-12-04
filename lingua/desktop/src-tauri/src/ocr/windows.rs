use std::path::Path;
use windows::{core::{HSTRING,Result}, Globalization::Language, Graphics::Imaging::BitmapDecoder,
    Media::Ocr::OcrEngine, Storage::{FileAccessMode,StorageFile}};

fn east_asian(c: char) -> bool {
    matches!(c as u32, 0x2e80..=0x9fff | 0xf900..=0xfaff | 0x20000..=0x323af | 0xff01..=0xff60)
}

// Windows inserts a space between OCR word objects, including adjacent
// Chinese characters. Use their original positions to preserve visible gaps.
fn line_text(line: &windows::Media::Ocr::OcrLine) -> Result<String> {
    let mut tokens = Vec::new();
    for word in line.Words()? {
        let text = word.Text()?.to_string();
        if !text.is_empty() { tokens.push((text, word.BoundingRect()?)); }
    }
    let original = line.Text()?.to_string();
    if tokens.iter().map(|(text,_)| text.as_str()).collect::<Vec<_>>().join(" ") != original {
        return Ok(original);
    }
    let mut result = String::new();
    for (i, (word, rect)) in tokens.iter().enumerate() {
        if i > 0 {
            let (previous, bounds) = &tokens[i-1];
            let adjacent = rect.X >= bounds.X && rect.X - (bounds.X + bounds.Width) < rect.Height.min(bounds.Height) * 0.36;
            if !(adjacent && previous.ends_with(east_asian) && word.starts_with(east_asian)) {
                result.push(' ');
            }
        }
        result.push_str(word);
    }
    Ok(result)
}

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
    for line in recognized.Lines()? { lines.push(line_text(&line)?); }
    Ok(lines.join("\n"))
}
