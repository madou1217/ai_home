using System;
using System.Collections.Generic;
using System.Globalization;
using System.IO;
using System.Linq;
using System.Text.Json;
using System.Text.RegularExpressions;
using System.Windows.Media;

namespace AihLumenClipboard.V15;

// MARK: - V15 Ten Logical Categories (Fixed Order, README §3.2)

public enum V15WinLogicalCategory
{
    All = 0,
    Text = 1,
    Code = 2,
    Link = 3,
    Image = 4,
    Color = 5,
    Document = 6,
    Audio = 7,
    Video = 8,
    OtherFile = 9
}

public static class V15WinLogicalCategoryExtensions
{
    public static readonly V15WinLogicalCategory[] AllOrdered =
    {
        V15WinLogicalCategory.All,
        V15WinLogicalCategory.Text,
        V15WinLogicalCategory.Code,
        V15WinLogicalCategory.Link,
        V15WinLogicalCategory.Image,
        V15WinLogicalCategory.Color,
        V15WinLogicalCategory.Document,
        V15WinLogicalCategory.Audio,
        V15WinLogicalCategory.Video,
        V15WinLogicalCategory.OtherFile
    };

    public static readonly V15WinLogicalCategory[] FilterableCategories =
    {
        V15WinLogicalCategory.Text,
        V15WinLogicalCategory.Code,
        V15WinLogicalCategory.Link,
        V15WinLogicalCategory.Image,
        V15WinLogicalCategory.Color,
        V15WinLogicalCategory.Document,
        V15WinLogicalCategory.Audio,
        V15WinLogicalCategory.Video,
        V15WinLogicalCategory.OtherFile
    };

    public static string GetLabel(this V15WinLogicalCategory category) => category switch
    {
        V15WinLogicalCategory.All => "全部",
        V15WinLogicalCategory.Text => "文本",
        V15WinLogicalCategory.Code => "代码",
        V15WinLogicalCategory.Link => "链接",
        V15WinLogicalCategory.Image => "图片",
        V15WinLogicalCategory.Color => "颜色",
        V15WinLogicalCategory.Document => "文档",
        V15WinLogicalCategory.Audio => "音频",
        V15WinLogicalCategory.Video => "视频",
        V15WinLogicalCategory.OtherFile => "其他文件",
        _ => "全部"
    };

    public static string GetNavGlyphId(this V15WinLogicalCategory category) => category switch
    {
        V15WinLogicalCategory.All => "all",
        V15WinLogicalCategory.Text => "text",
        V15WinLogicalCategory.Code => "lang-unknown",
        V15WinLogicalCategory.Link => "link",
        V15WinLogicalCategory.Image => "image",
        V15WinLogicalCategory.Color => "color",
        V15WinLogicalCategory.Document => "doc",
        V15WinLogicalCategory.Audio => "audio",
        V15WinLogicalCategory.Video => "video",
        V15WinLogicalCategory.OtherFile => "batch",
        _ => "all"
    };
}

// MARK: - Content Identity Model (§18.1, §18.2)

public enum V15WinContentFamily
{
    Text,
    Code,
    Image,
    Color,
    Link,
    Document,
    Audio,
    Video,
    Archive,
    Collection,
    File
}

public enum V15WinIdentityConfidence
{
    Confirmed,
    Probable,
    Unknown
}

public enum V15WinPreviewAvailability
{
    Ready,
    Loading,
    Unsupported,
    Missing,
    Locked,
    Error
}

public sealed record V15WinLanguageDescriptor(
    string Id,
    string DisplayName,
    string Monogram,
    string ColorHex);

public sealed record V15WinContentIdentity(
    V15WinContentFamily Family,
    string Subtype,
    string? Language,
    V15WinIdentityConfidence Confidence,
    string GlyphId,
    string DisplayName,
    V15WinLogicalCategory LogicalCategory,
    string? RendererId,
    V15WinPreviewAvailability PreviewAvailability,
    string LightColorHex)
{
    public Color GetTintColor(bool isDark)
    {
        var baseColor = V15WinColor.Hex(LightColorHex);
        // Source: paste-lumen-v15.html line 180: `.dark .v14-glyph { color: color-mix(in srgb, var(--glyph) 77%, #e9f4ff) }`
        return isDark ? V15WinColor.Mix(baseColor, V15WinColor.Hex("#e9f4ff"), 0.23) : baseColor;
    }
}

/// <summary>
/// Single source of truth for V15 content semantic identity across Orbit, Library, and Quick Look (§18.1, §18.2).
/// Separates visual type/language identity from renderer availability.
/// </summary>
public sealed class V15WinContentIdentityRegistry
{
    public static V15WinContentIdentityRegistry Shared { get; } = new();

    private readonly record struct OverrideEntry(V15WinContentFamily Family, string? Language);

    private readonly Dictionary<string, OverrideEntry> _userOverrides = new(StringComparer.Ordinal);

    // V14/V15 47-language + unknown registry verbatim from paste-lumen-v15.html (`v14Lang`)
    public static readonly IReadOnlyDictionary<string, V15WinLanguageDescriptor> Languages = BuildLanguageMap();

    private static Dictionary<string, V15WinLanguageDescriptor> BuildLanguageMap()
    {
        (string Id, string Name, string Mono, string Hex)[] specs =
        {
            ("js", "JavaScript", "JS", "#c99a25"),
            ("ts", "TypeScript", "TS", "#397ac5"),
            ("go", "Go", "GO", "#168fae"),
            ("php", "PHP", "php", "#7975bc"),
            ("py", "Python", "Py", "#397eac"),
            ("rs", "Rust", "Rs", "#b66b47"),
            ("sql", "SQL", "SQL", "#8a69bd"),
            ("sh", "Shell", ">_", "#378c72"),
            ("json", "JSON", "{ }", "#a28b43"),
            ("css", "CSS", "CSS", "#7762bd"),
            ("yaml", "YAML", "Y", "#ba6277"),
            ("html", "HTML", "HTML", "#c66a43"),
            ("svg", "SVG", "SVG", "#bc8a37"),
            ("md", "Markdown", "M↓", "#5a7fae"),
            ("csv", "CSV", "CSV", "#4a957e"),
            ("xml", "XML", "XML", "#b47d46"),
            ("java", "Java", "J", "#be704e"),
            ("cpp", "C++", "C++", "#557bb6"),
            ("c", "C", "C", "#617cae"),
            ("cs", "C#", "C#", "#8a65b9"),
            ("rb", "Ruby", "Rb", "#c2586c"),
            ("swift", "Swift", "Sw", "#da7955"),
            ("kt", "Kotlin", "Kt", "#9667cf"),
            ("dart", "Dart", "Da", "#3295b5"),
            ("lua", "Lua", "Lua", "#646ab9"),
            ("r", "R", "R", "#537fae"),
            ("ps1", "PowerShell", "PS", "#477db9"),
            ("bat", "Batch", "BAT", "#65778b"),
            ("fish", "Fish", "><", "#389a91"),
            ("zsh", "Zsh", "Z", "#688c66"),
            ("toml", "TOML", "T", "#a57852"),
            ("ini", "INI", "INI", "#8b819d"),
            ("docker", "Dockerfile", "D", "#348bbe"),
            ("make", "Makefile", "Mk", "#6f8a5e"),
            ("vue", "Vue", "V", "#339e83"),
            ("svelte", "Svelte", "S", "#dc7857"),
            ("jsx", "JSX", "JX", "#38a2b9"),
            ("tsx", "TSX", "TX", "#3b88be"),
            ("scala", "Scala", "Sc", "#bf5c5c"),
            ("ex", "Elixir", "Ex", "#886ab9"),
            ("hs", "Haskell", "λ", "#8072b4"),
            ("zig", "Zig", "Z", "#bb8a33"),
            ("pl", "Perl", "Pl", "#647db0"),
            ("proto", "Protobuf", "Pb", "#678d9b"),
            ("graphql", "GraphQL", "G", "#bd65a0"),
            ("diff", "Diff", "±", "#628d73"),
            ("unknown", "未知语言", "<>", "#7e8a9c")
        };
        var map = new Dictionary<string, V15WinLanguageDescriptor>(StringComparer.OrdinalIgnoreCase);
        foreach (var (id, name, mono, hex) in specs)
        {
            map[id] = new V15WinLanguageDescriptor(id, name, mono, hex);
        }
        return map;
    }

    private static readonly Dictionary<string, string> ExtensionToLanguage = new(StringComparer.OrdinalIgnoreCase)
    {
        ["js"] = "js", ["mjs"] = "js", ["cjs"] = "js",
        ["ts"] = "ts", ["mts"] = "ts", ["cts"] = "ts",
        ["jsx"] = "jsx", ["tsx"] = "tsx",
        ["go"] = "go", ["php"] = "php",
        ["py"] = "py", ["pyw"] = "py",
        ["rs"] = "rs", ["sql"] = "sql",
        ["sh"] = "sh", ["bash"] = "sh", ["shell"] = "sh",
        ["zsh"] = "zsh", ["fish"] = "fish",
        ["json"] = "json", ["jsonl"] = "json",
        ["css"] = "css", ["scss"] = "css", ["less"] = "css",
        ["yaml"] = "yaml", ["yml"] = "yaml",
        ["html"] = "html", ["htm"] = "html",
        ["svg"] = "svg",
        ["md"] = "md", ["markdown"] = "md",
        ["xml"] = "xml", ["plist"] = "xml", ["xaml"] = "xml", ["csproj"] = "xml",
        ["java"] = "java",
        ["cpp"] = "cpp", ["cc"] = "cpp", ["cxx"] = "cpp", ["hpp"] = "cpp", ["hxx"] = "cpp",
        ["c"] = "c", ["h"] = "c",
        ["cs"] = "cs", ["rb"] = "rb", ["swift"] = "swift",
        ["kt"] = "kt", ["kts"] = "kt",
        ["dart"] = "dart", ["lua"] = "lua", ["r"] = "r",
        ["ps1"] = "ps1", ["psm1"] = "ps1",
        ["bat"] = "bat", ["cmd"] = "bat",
        ["toml"] = "toml",
        ["ini"] = "ini", ["conf"] = "ini", ["cfg"] = "ini", ["env"] = "ini",
        ["vue"] = "vue", ["svelte"] = "svelte", ["scala"] = "scala",
        ["ex"] = "ex", ["exs"] = "ex",
        ["hs"] = "hs", ["zig"] = "zig",
        ["pl"] = "pl", ["pm"] = "pl", ["raku"] = "pl",
        ["proto"] = "proto",
        ["graphql"] = "graphql", ["gql"] = "graphql",
        ["diff"] = "diff", ["patch"] = "diff"
    };

    private static readonly Dictionary<string, string> LanguageAliases = new(StringComparer.OrdinalIgnoreCase)
    {
        ["javascript"] = "js", ["typescript"] = "ts", ["python"] = "py",
        ["rust"] = "rs", ["golang"] = "go", ["bash"] = "sh", ["shell"] = "sh",
        ["powershell"] = "ps1", ["ruby"] = "rb", ["csharp"] = "cs",
        ["c++"] = "cpp", ["c#"] = "cs", ["markdown"] = "md", ["kotlin"] = "kt",
        ["yml"] = "yaml", ["htm"] = "html", ["dockerfile"] = "docker",
        ["makefile"] = "make", ["gnumakefile"] = "make", ["gql"] = "graphql", ["patch"] = "diff"
    };

    private static readonly HashSet<string> PdfExtensions = new(StringComparer.OrdinalIgnoreCase) { "pdf" };
    private static readonly HashSet<string> WordExtensions = new(StringComparer.OrdinalIgnoreCase) { "doc", "docx", "odt", "rtf" };
    private static readonly HashSet<string> SheetExtensions = new(StringComparer.OrdinalIgnoreCase) { "xls", "xlsx", "ods" };
    private static readonly HashSet<string> SlideExtensions = new(StringComparer.OrdinalIgnoreCase) { "ppt", "pptx", "odp", "key" };
    private static readonly HashSet<string> CsvExtensions = new(StringComparer.OrdinalIgnoreCase) { "csv", "tsv" };
    private static readonly HashSet<string> AudioExtensions = new(StringComparer.OrdinalIgnoreCase) { "mp3", "wav", "flac", "aac", "m4a", "ogg", "opus", "aiff", "aif", "wma" };
    private static readonly HashSet<string> VideoExtensions = new(StringComparer.OrdinalIgnoreCase) { "mp4", "mov", "webm", "mkv", "avi", "m4v", "wmv" };
    private static readonly HashSet<string> ImageExtensions = new(StringComparer.OrdinalIgnoreCase) { "png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff", "heic", "avif", "ico" };
    private static readonly HashSet<string> ArchiveExtensions = new(StringComparer.OrdinalIgnoreCase) { "zip", "rar", "7z", "tar", "gz", "bz2", "xz", "tgz" };
    private static readonly HashSet<string> FontExtensions = new(StringComparer.OrdinalIgnoreCase) { "ttf", "otf", "woff", "woff2" };
    private static readonly HashSet<string> DatabaseExtensions = new(StringComparer.OrdinalIgnoreCase) { "db", "sqlite", "sqlite3", "mdb" };
    private static readonly HashSet<string> PackageExtensions = new(StringComparer.OrdinalIgnoreCase) { "dmg", "pkg", "exe", "msi", "msix", "appimage", "deb", "rpm", "apk" };
    private static readonly HashSet<string> PlainTextExtensions = new(StringComparer.OrdinalIgnoreCase) { "txt", "log" };

    // Precompiled high-confidence structural language matchers (§18.1 — never misclassify prose).
    private static readonly Regex ReShebangBash = new(@"^#![^\n]*(?:bash|/sh\b)", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReShebangZsh = new(@"^#![^\n]*zsh\b", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReShebangFish = new(@"^#![^\n]*fish\b", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReShebangPython = new(@"^#![^\n]*python", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex RePhp = new(@"^\s*<\?php\b|\bnamespace\s+\w+\\\w+", RegexOptions.Compiled);
    private static readonly Regex ReGoPkg = new(@"^\s*package\s+\w+", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReGoFunc = new(@"\bfunc\s+(?:\([^)]+\)\s*)?\w+\s*\(", RegexOptions.Compiled);
    private static readonly Regex ReRust = new(@"\b(?:pub\s+)?fn\s+\w+\s*\(|\buse\s+\w+::", RegexOptions.Compiled);
    private static readonly Regex ReSql = new(@"\b(?:SELECT\s+.+\s+FROM\s+\w+|INSERT\s+INTO\s+\w+|CREATE\s+TABLE\s+\w+|UPDATE\s+\w+\s+SET\s+\w+)\b", RegexOptions.IgnoreCase | RegexOptions.Singleline | RegexOptions.Compiled);
    private static readonly Regex RePython = new(@"^\s*(?:async\s+)?def\s+\w+\s*\(|^\s*from\s+[A-Za-z0-9_.]+\s+import\s+[A-Za-z0-9_*]+", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReShell = new(@"^\s*(?:set\s+-[euo]+|export\s+[A-Z_][A-Z0-9_]*=|for\s+\w+\s+in\s+.+;\s*do\b)", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReSwift = new(@"^\s*import\s+(?:AppKit|Foundation|SwiftUI|UIKit|CoreGraphics|QuartzCore)\b|^\s*(?:final\s+|public\s+|private\s+|internal\s+)?(?:struct|class|enum|protocol)\s+[A-Z]\w*[^{]*\{", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReTs = new(@"\b(?:interface\s+[A-Z]\w*\s*\{|type\s+[A-Z]\w*\s*=)|\b\w+\s*:\s*(?:string|number|boolean|Promise<)\b", RegexOptions.Compiled);
    private static readonly Regex ReJs = new(@"^\s*(?:export\s+)?(?:async\s+)?function\s+\w+\s*\(|^\s*(?:export\s+)?(?:const|let)\s+\w+\s*=\s*(?:async\s*)?(?:\([^)]*\)\s*=>|\{|\[|new\s+)", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReCss = new(@"^\s*(?:transition|background|color|display|font-size|will-change|grid-template-columns|margin|padding)\s*:\s*[^;\n]+;", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReSvg = new(@"^\s*<svg\b", RegexOptions.IgnoreCase | RegexOptions.Compiled);
    private static readonly Regex ReHtml = new(@"^\s*(?:<!doctype\s+html|<html\b)", RegexOptions.IgnoreCase | RegexOptions.Compiled);
    private static readonly Regex ReXml = new(@"^\s*<\?xml\b", RegexOptions.IgnoreCase | RegexOptions.Compiled);
    private static readonly Regex ReMarkdownHeading = new(@"^\s*#\s+\S", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReMarkdownSecondary = new(@"\n\s*(?:##\s|\*\*|```)", RegexOptions.Compiled);
    private static readonly Regex ReCInclude = new(@"^\s*#include\s*<[^>]+>", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReCpp = new(@"\bstd::|\bnamespace\s+\w+", RegexOptions.Compiled);
    private static readonly Regex ReCSharp = new(@"^\s*using\s+System(?:\.\w+)*;|public\s+(?:sealed\s+|static\s+|partial\s+)?class\s+[A-Z]\w*", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReJava = new(@"^\s*public\s+(?:final\s+)?class\s+[A-Z]\w*\s*\{", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReKotlin = new(@"^\s*data\s+class\s+[A-Z]\w*\s*\(|^\s*fun\s+\w+\s*\([^)]*\)\s*(?:=|\{)", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReDiff = new(@"^(?:diff\s+--git\s+|---\s+\S+\n\+\+\+\s+\S+|@@\s+-\d+(?:,\d+)?\s+\+\d+(?:,\d+)?\s+@@)", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReDockerfile = new(@"^\s*FROM\s+[A-Za-z0-9._:/-]+", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReDockerDirective = new(@"^\s*(?:RUN|COPY|ADD|WORKDIR|CMD|ENTRYPOINT|ENV|EXPOSE)\s+", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReYamlKey = new(@"^[a-zA-Z_][\w-]*:\s*$", RegexOptions.Multiline | RegexOptions.Compiled);
    private static readonly Regex ReYamlIndent = new(@"^\s{2,}[a-zA-Z_][\w-]*:\s+\S", RegexOptions.Multiline | RegexOptions.Compiled);

    private V15WinContentIdentityRegistry() { }

    public void SetLanguageOverride(string itemId, string language)
    {
        _userOverrides[itemId] = new OverrideEntry(V15WinContentFamily.Code, NormalizeLanguageId(language));
    }

    public void SetFamilyOverride(string itemId, V15WinContentFamily family, string? language = null)
    {
        _userOverrides[itemId] = new OverrideEntry(family, language is not null ? NormalizeLanguageId(language) : null);
    }

    public void ClearOverride(string itemId) => _userOverrides.Remove(itemId);

    public string NormalizeLanguageId(string? raw)
    {
        var lower = (raw ?? string.Empty).Trim().ToLowerInvariant();
        if (LanguageAliases.TryGetValue(lower, out var alias)) return alias;
        if (ExtensionToLanguage.TryGetValue(lower, out var ext)) return ext;
        if (Languages.ContainsKey(lower)) return lower;
        return "unknown";
    }

    public V15WinLanguageDescriptor GetLanguageDescriptor(string? langId)
    {
        var norm = NormalizeLanguageId(langId);
        return Languages.TryGetValue(norm, out var desc) ? desc : Languages["unknown"];
    }

    public V15WinContentIdentity Resolve(LumenClipboardItem item)
    {
        if (_userOverrides.TryGetValue(item.Id, out var ov))
        {
            if (ov.Family == V15WinContentFamily.Code)
            {
                return MakeCodeIdentity(ov.Language ?? "unknown", V15WinIdentityConfidence.Confirmed, V15WinPreviewAvailability.Ready);
            }
            if (ov.Family == V15WinContentFamily.Text)
            {
                return MakeTextIdentity(V15WinIdentityConfidence.Confirmed);
            }
        }

        var kind = (item.Kind ?? string.Empty).Trim().ToLowerInvariant();
        var mime = (item.Mime ?? string.Empty).Trim().ToLowerInvariant();

        switch (kind)
        {
            case "image":
                return new V15WinContentIdentity(
                    V15WinContentFamily.Image,
                    ExtractImageSubtype(mime, item.PrimaryFilePath),
                    null,
                    V15WinIdentityConfidence.Confirmed,
                    "image",
                    "图片",
                    V15WinLogicalCategory.Image,
                    "native.image",
                    item.Materialized ? V15WinPreviewAvailability.Ready : V15WinPreviewAvailability.Loading,
                    "#488d9a");

            case "link":
                return new V15WinContentIdentity(
                    V15WinContentFamily.Link,
                    "url",
                    null,
                    V15WinIdentityConfidence.Confirmed,
                    "link",
                    "链接",
                    V15WinLogicalCategory.Link,
                    "native.link",
                    V15WinPreviewAvailability.Ready,
                    "#368e9c");

            case "file":
                if (item.SafeFiles.Count > 1)
                {
                    return ResolveFileCollection(item.SafeFiles, item.Materialized);
                }
                if (item.PrimaryFilePath is { } singlePath)
                {
                    return ResolveFilePath(singlePath, mime, item.Materialized);
                }
                if (!string.IsNullOrEmpty(mime))
                {
                    return ResolveMimeOnly(mime, item.Materialized);
                }
                return MakeUnknownFileIdentity(item.Materialized ? V15WinPreviewAvailability.Unsupported : V15WinPreviewAvailability.Missing);

            default:
                if (mime.StartsWith("image/", StringComparison.Ordinal) && mime != "image/svg+xml")
                {
                    return new V15WinContentIdentity(
                        V15WinContentFamily.Image, ExtractImageSubtype(mime, null), null,
                        V15WinIdentityConfidence.Confirmed, "image", "图片",
                        V15WinLogicalCategory.Image, "native.image", V15WinPreviewAvailability.Ready, "#488d9a");
                }
                var trimmed = item.EffectiveText.Trim();
                if (!string.IsNullOrEmpty(trimmed) && V15WinColor.TryParseAnyColor(trimmed, out _))
                {
                    return new V15WinContentIdentity(
                        V15WinContentFamily.Color,
                        trimmed.StartsWith('#') ? "hex" : "color",
                        null,
                        V15WinIdentityConfidence.Confirmed,
                        "color",
                        "颜色",
                        V15WinLogicalCategory.Color,
                        "native.color",
                        V15WinPreviewAvailability.Ready,
                        "#8e73ba");
                }
                if (IsSingleUrl(trimmed))
                {
                    return new V15WinContentIdentity(
                        V15WinContentFamily.Link, "url", null,
                        V15WinIdentityConfidence.Confirmed, "link", "链接",
                        V15WinLogicalCategory.Link, "native.link", V15WinPreviewAvailability.Ready, "#368e9c");
                }
                var detectedLang = DetectHighConfidenceCodeLanguage(trimmed);
                if (detectedLang is not null)
                {
                    return MakeCodeIdentity(detectedLang, V15WinIdentityConfidence.Probable, V15WinPreviewAvailability.Ready);
                }
                return MakeTextIdentity(V15WinIdentityConfidence.Confirmed);
        }
    }

    public V15WinContentIdentity ResolveFileCollection(IReadOnlyList<string> paths, bool materialized = true)
    {
        var clean = paths.Select(p => (p ?? string.Empty).Trim()).Where(p => p.Length > 0).ToList();
        if (clean.Count <= 1)
        {
            return clean.Count == 1
                ? ResolveFilePath(clean[0], string.Empty, materialized)
                : MakeUnknownFileIdentity(V15WinPreviewAvailability.Missing);
        }

        var children = clean.Select(p => ResolveFilePath(p, string.Empty, materialized)).ToList();
        var avail = materialized ? V15WinPreviewAvailability.Ready : V15WinPreviewAvailability.Loading;

        if (children.All(c => c.Family == V15WinContentFamily.Audio))
        {
            return new V15WinContentIdentity(
                V15WinContentFamily.Collection, "musicgroup", null,
                V15WinIdentityConfidence.Confirmed, "musicgroup", "音频集合",
                V15WinLogicalCategory.Audio, "native.audio", avail, "#936ac3");
        }
        if (children.All(c => c.Family == V15WinContentFamily.Image))
        {
            return new V15WinContentIdentity(
                V15WinContentFamily.Collection, "imagegroup", null,
                V15WinIdentityConfidence.Confirmed, "image", "图片集合",
                V15WinLogicalCategory.Image, "native.image", avail, "#488d9a");
        }
        if (children.All(c => c.Family == V15WinContentFamily.Video))
        {
            return new V15WinContentIdentity(
                V15WinContentFamily.Collection, "videogroup", null,
                V15WinIdentityConfidence.Confirmed, "video", "视频集合",
                V15WinLogicalCategory.Video, "native.video", avail, "#657dbf");
        }
        return new V15WinContentIdentity(
            V15WinContentFamily.Collection, "batch", null,
            V15WinIdentityConfidence.Confirmed, "batch", "文件集合",
            V15WinLogicalCategory.OtherFile, "native.collection", avail, "#7c79b5");
    }

    public V15WinContentIdentity ResolveFilePath(string path, string rawMime = "", bool materialized = true)
    {
        var trimmed = (path ?? string.Empty).Trim();
        var mime = (rawMime ?? string.Empty).Trim().ToLowerInvariant();
        var fileName = Path.GetFileName(trimmed).ToLowerInvariant();
        var ext = Path.GetExtension(trimmed).TrimStart('.').ToLowerInvariant();

        var isDir = trimmed.EndsWith('\\') || trimmed.EndsWith('/') || Directory.Exists(trimmed);
        if (isDir)
        {
            return new V15WinContentIdentity(
                V15WinContentFamily.File, "folder", null,
                V15WinIdentityConfidence.Confirmed, "folder", "文件夹",
                V15WinLogicalCategory.OtherFile, "native.folder",
                Directory.Exists(trimmed) ? V15WinPreviewAvailability.Ready : V15WinPreviewAvailability.Missing,
                "#bd9652");
        }

        var avail = materialized ? V15WinPreviewAvailability.Ready : V15WinPreviewAvailability.Loading;

        if (fileName == "dockerfile") return MakeCodeIdentity("docker", V15WinIdentityConfidence.Confirmed, avail);
        if (fileName is "makefile" or "gnumakefile") return MakeCodeIdentity("make", V15WinIdentityConfidence.Confirmed, avail);

        if (PdfExtensions.Contains(ext) || mime == "application/pdf")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Document, "pdf", null, V15WinIdentityConfidence.Confirmed, "pdf", "PDF", V15WinLogicalCategory.Document, "native.pdf", avail, "#c6616c");
        }
        if (WordExtensions.Contains(ext)
            || mime is "application/msword" or "application/vnd.openxmlformats-officedocument.wordprocessingml.document" or "application/vnd.oasis.opendocument.text" or "application/rtf")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Document, string.IsNullOrEmpty(ext) ? "docx" : ext, null, V15WinIdentityConfidence.Confirmed, "doc", "Word 文档", V15WinLogicalCategory.Document, ext == "docx" ? "native.office" : null, ext == "docx" ? avail : V15WinPreviewAvailability.Unsupported, "#4b7fbd");
        }
        if (SheetExtensions.Contains(ext)
            || mime is "application/vnd.ms-excel" or "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" or "application/vnd.oasis.opendocument.spreadsheet")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Document, string.IsNullOrEmpty(ext) ? "xlsx" : ext, null, V15WinIdentityConfidence.Confirmed, "sheet", "Excel 工作簿", V15WinLogicalCategory.Document, ext == "xlsx" ? "native.office" : null, ext == "xlsx" ? avail : V15WinPreviewAvailability.Unsupported, "#398c6e");
        }
        if (SlideExtensions.Contains(ext)
            || mime is "application/vnd.ms-powerpoint" or "application/vnd.openxmlformats-officedocument.presentationml.presentation" or "application/vnd.oasis.opendocument.presentation")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Document, string.IsNullOrEmpty(ext) ? "pptx" : ext, null, V15WinIdentityConfidence.Confirmed, "slides", "演示文稿", V15WinLogicalCategory.Document, ext == "pptx" ? "native.office" : null, ext == "pptx" ? avail : V15WinPreviewAvailability.Unsupported, "#bc7658");
        }
        if (CsvExtensions.Contains(ext) || mime is "text/csv" or "text/tab-separated-values")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Document, string.IsNullOrEmpty(ext) ? "csv" : ext, "csv", V15WinIdentityConfidence.Confirmed, "csv", "CSV 表格", V15WinLogicalCategory.Document, "native.text", avail, "#4b957f");
        }
        if (AudioExtensions.Contains(ext) || mime.StartsWith("audio/", StringComparison.Ordinal))
        {
            return new V15WinContentIdentity(V15WinContentFamily.Audio, string.IsNullOrEmpty(ext) ? "audio" : ext, null, V15WinIdentityConfidence.Confirmed, "audio", "音频", V15WinLogicalCategory.Audio, "native.audio", avail, "#8a65bd");
        }
        if (VideoExtensions.Contains(ext) || mime.StartsWith("video/", StringComparison.Ordinal))
        {
            return new V15WinContentIdentity(V15WinContentFamily.Video, string.IsNullOrEmpty(ext) ? "video" : ext, null, V15WinIdentityConfidence.Confirmed, "video", "视频", V15WinLogicalCategory.Video, "native.video", avail, "#657dbf");
        }
        if (ext == "svg" || mime == "image/svg+xml")
        {
            return MakeCodeIdentity("svg", V15WinIdentityConfidence.Confirmed, avail);
        }
        if (ImageExtensions.Contains(ext) || mime.StartsWith("image/", StringComparison.Ordinal))
        {
            return new V15WinContentIdentity(V15WinContentFamily.Image, string.IsNullOrEmpty(ext) ? "image" : ext, null, V15WinIdentityConfidence.Confirmed, "image", "图片", V15WinLogicalCategory.Image, "native.image", avail, "#488d9a");
        }
        if (ExtensionToLanguage.TryGetValue(ext, out var langId))
        {
            return MakeCodeIdentity(langId, V15WinIdentityConfidence.Confirmed, avail);
        }
        if (ArchiveExtensions.Contains(ext)
            || mime is "application/zip" or "application/x-zip-compressed" or "application/x-rar-compressed" or "application/x-7z-compressed" or "application/x-tar" or "application/gzip")
        {
            return new V15WinContentIdentity(V15WinContentFamily.Archive, string.IsNullOrEmpty(ext) ? "archive" : ext, null, V15WinIdentityConfidence.Confirmed, "archive", ext == "zip" ? "ZIP 压缩包" : "压缩包", V15WinLogicalCategory.OtherFile, "native.file", ext == "zip" ? avail : V15WinPreviewAvailability.Unsupported, "#b38a4f");
        }
        if (FontExtensions.Contains(ext) || mime.StartsWith("font/", StringComparison.Ordinal))
        {
            return new V15WinContentIdentity(V15WinContentFamily.File, "font", null, V15WinIdentityConfidence.Confirmed, "font", "字体", V15WinLogicalCategory.OtherFile, "native.file", V15WinPreviewAvailability.Unsupported, "#7b79b5");
        }
        if (DatabaseExtensions.Contains(ext) || mime == "application/x-sqlite3")
        {
            return new V15WinContentIdentity(V15WinContentFamily.File, "database", null, V15WinIdentityConfidence.Confirmed, "database", "数据库", V15WinLogicalCategory.OtherFile, "native.file", V15WinPreviewAvailability.Unsupported, "#688ca4");
        }
        if (PackageExtensions.Contains(ext))
        {
            return new V15WinContentIdentity(V15WinContentFamily.File, "package", null, V15WinIdentityConfidence.Confirmed, "package", "安装包", V15WinLogicalCategory.OtherFile, "native.file", V15WinPreviewAvailability.Unsupported, "#6d8bb1");
        }
        if (PlainTextExtensions.Contains(ext) || mime == "text/plain")
        {
            return MakeTextIdentity(V15WinIdentityConfidence.Confirmed);
        }
        return MakeUnknownFileIdentity(materialized ? V15WinPreviewAvailability.Unsupported : V15WinPreviewAvailability.Missing);
    }

    public V15WinContentIdentity ResolveForCategory(V15WinLogicalCategory category) => category switch
    {
        V15WinLogicalCategory.All => new V15WinContentIdentity(V15WinContentFamily.Collection, "all", null, V15WinIdentityConfidence.Confirmed, "all", "全部", V15WinLogicalCategory.All, null, V15WinPreviewAvailability.Ready, "#546de1"),
        V15WinLogicalCategory.Text => MakeTextIdentity(V15WinIdentityConfidence.Confirmed),
        V15WinLogicalCategory.Code => MakeCodeIdentity("unknown", V15WinIdentityConfidence.Confirmed, V15WinPreviewAvailability.Ready),
        V15WinLogicalCategory.Link => new V15WinContentIdentity(V15WinContentFamily.Link, "url", null, V15WinIdentityConfidence.Confirmed, "link", "链接", V15WinLogicalCategory.Link, "native.link", V15WinPreviewAvailability.Ready, "#368e9c"),
        V15WinLogicalCategory.Image => new V15WinContentIdentity(V15WinContentFamily.Image, "image", null, V15WinIdentityConfidence.Confirmed, "image", "图片", V15WinLogicalCategory.Image, "native.image", V15WinPreviewAvailability.Ready, "#488d9a"),
        V15WinLogicalCategory.Color => new V15WinContentIdentity(V15WinContentFamily.Color, "hex", null, V15WinIdentityConfidence.Confirmed, "color", "颜色", V15WinLogicalCategory.Color, "native.color", V15WinPreviewAvailability.Ready, "#8e73ba"),
        V15WinLogicalCategory.Document => new V15WinContentIdentity(V15WinContentFamily.Document, "doc", null, V15WinIdentityConfidence.Confirmed, "doc", "文档", V15WinLogicalCategory.Document, "native.office", V15WinPreviewAvailability.Ready, "#4b7fbd"),
        V15WinLogicalCategory.Audio => new V15WinContentIdentity(V15WinContentFamily.Audio, "audio", null, V15WinIdentityConfidence.Confirmed, "audio", "音频", V15WinLogicalCategory.Audio, "native.audio", V15WinPreviewAvailability.Ready, "#8a65bd"),
        V15WinLogicalCategory.Video => new V15WinContentIdentity(V15WinContentFamily.Video, "video", null, V15WinIdentityConfidence.Confirmed, "video", "视频", V15WinLogicalCategory.Video, "native.video", V15WinPreviewAvailability.Ready, "#657dbf"),
        V15WinLogicalCategory.OtherFile => new V15WinContentIdentity(V15WinContentFamily.Collection, "batch", null, V15WinIdentityConfidence.Confirmed, "batch", "其他文件", V15WinLogicalCategory.OtherFile, "native.file", V15WinPreviewAvailability.Ready, "#7c79b5"),
        _ => MakeTextIdentity(V15WinIdentityConfidence.Confirmed)
    };

    private V15WinContentIdentity ResolveMimeOnly(string mime, bool materialized)
    {
        return ResolveFilePath(string.Empty, mime, materialized);
    }

    private V15WinContentIdentity MakeCodeIdentity(string language, V15WinIdentityConfidence confidence, V15WinPreviewAvailability availability)
    {
        var desc = GetLanguageDescriptor(language);
        return new V15WinContentIdentity(
            V15WinContentFamily.Code,
            desc.Id,
            desc.Id,
            confidence,
            $"lang-{desc.Id}",
            desc.DisplayName,
            V15WinLogicalCategory.Code,
            "native.code",
            availability,
            desc.ColorHex);
    }

    private static V15WinContentIdentity MakeTextIdentity(V15WinIdentityConfidence confidence) => new(
        V15WinContentFamily.Text, "plain", null, confidence,
        "text", "文本", V15WinLogicalCategory.Text, "native.text",
        V15WinPreviewAvailability.Ready, "#777fae");

    private static V15WinContentIdentity MakeUnknownFileIdentity(V15WinPreviewAvailability availability) => new(
        V15WinContentFamily.File, "unknown", null, V15WinIdentityConfidence.Unknown,
        "unknown", "未知文件", V15WinLogicalCategory.OtherFile, "native.file",
        availability, "#7e8a9c");

    private static string ExtractImageSubtype(string mime, string? path)
    {
        if (!string.IsNullOrEmpty(path))
        {
            var ext = Path.GetExtension(path).TrimStart('.').ToLowerInvariant();
            if (!string.IsNullOrEmpty(ext)) return ext;
        }
        if (mime.StartsWith("image/", StringComparison.Ordinal) && mime.Length > 6)
        {
            return mime[6..];
        }
        return "png";
    }

    private static bool IsSingleUrl(string trimmed)
    {
        if (string.IsNullOrWhiteSpace(trimmed)) return false;
        if (trimmed.Contains('\n') || trimmed.Contains('\r') || trimmed.Contains(' ')) return false;
        return (trimmed.StartsWith("http://", StringComparison.OrdinalIgnoreCase)
            || trimmed.StartsWith("https://", StringComparison.OrdinalIgnoreCase))
            && Uri.TryCreate(trimmed, UriKind.Absolute, out var uri)
            && !string.IsNullOrEmpty(uri.Host);
    }

    /// <summary>
    /// High-confidence structural code detection for clipboard text without file extension (§18.1).
    /// Returns null for plain prose or ambiguous snippets so chat messages stay text.
    /// </summary>
    public string? DetectHighConfidenceCodeLanguage(string raw)
    {
        if (string.IsNullOrEmpty(raw)) return null;
        var sample = raw.Length > 12_000 ? raw[..12_000] : raw;
        var trimmed = sample.Trim();
        if (trimmed.Length < 6) return null;

        if (ReShebangBash.IsMatch(trimmed)) return "sh";
        if (ReShebangZsh.IsMatch(trimmed)) return "zsh";
        if (ReShebangFish.IsMatch(trimmed)) return "fish";
        if (ReShebangPython.IsMatch(trimmed)) return "py";
        if (RePhp.IsMatch(trimmed)) return "php";
        if (ReSvg.IsMatch(trimmed)) return "svg";
        if (ReHtml.IsMatch(trimmed)) return "html";
        if (ReXml.IsMatch(trimmed)) return "xml";
        if (ReSql.IsMatch(trimmed)) return "sql";

        if ((trimmed.StartsWith('{') && trimmed.EndsWith('}')) || (trimmed.StartsWith('[') && trimmed.EndsWith(']')))
        {
            try
            {
                using var _ = JsonDocument.Parse(trimmed);
                return "json";
            }
            catch { }
        }

        if (!trimmed.Contains('\n')) return null;

        if (ReDiff.IsMatch(trimmed)) return "diff";
        if (ReDockerfile.IsMatch(trimmed) && ReDockerDirective.IsMatch(trimmed)) return "docker";
        if (ReCInclude.IsMatch(trimmed)) return ReCpp.IsMatch(trimmed) ? "cpp" : "c";
        if (ReGoPkg.IsMatch(trimmed) && ReGoFunc.IsMatch(trimmed)) return "go";
        if (ReRust.IsMatch(trimmed)) return "rs";
        if (ReCSharp.IsMatch(trimmed)) return "cs";
        if (ReSwift.IsMatch(trimmed)) return "swift";
        if (RePython.IsMatch(trimmed)) return "py";
        if (ReShell.IsMatch(trimmed)) return "sh";
        if (ReKotlin.IsMatch(trimmed)) return "kt";
        if (ReJava.IsMatch(trimmed)) return "java";
        if (ReTs.IsMatch(trimmed)) return "ts";
        if (ReJs.IsMatch(trimmed)) return "js";
        if (ReCss.IsMatch(trimmed)) return "css";
        if (ReMarkdownHeading.IsMatch(trimmed) && ReMarkdownSecondary.IsMatch(trimmed)) return "md";
        if (ReYamlKey.IsMatch(trimmed) && ReYamlIndent.IsMatch(trimmed)) return "yaml";

        return null;
    }
}

public static class V15WinClipboardItemExtensions
{
    public static V15WinContentIdentity GetV15Identity(this LumenClipboardItem item)
        => V15WinContentIdentityRegistry.Shared.Resolve(item);

    public static V15WinLogicalCategory GetV15LogicalCategory(this LumenClipboardItem item)
        => V15WinContentIdentityRegistry.Shared.Resolve(item).LogicalCategory;
}
