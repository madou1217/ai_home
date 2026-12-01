"""Single-source-of-truth V15 semantic content identity registry and Linux source attribution.

Implements README-Lumen-V15.md §3.2 (10 fixed logical categories), §5 (source attribution),
and §18.1 / §18.2 (`ContentIdentityRegistry` with 48 language descriptors and high-confidence
structural classification that never misclassifies prose or falls back unknown code to JS).
"""

from __future__ import annotations

import json
import os
import re
from dataclasses import dataclass
from enum import Enum
from pathlib import Path
from typing import Optional
from urllib.parse import urlparse

from ..capabilities import Gdk, Gio, Gtk
from ..models import Classifier, ClipboardItem
from .tokens import ColorRGBA, V15Color


class LogicalCategory(Enum):
    """Fixed 10-category logical order shared by Optical Dots 3.0 & Native Library (§3.2)."""

    ALL = "all"
    TEXT = "text"
    CODE = "code"
    LINK = "link"
    IMAGE = "image"
    COLOR = "color"
    DOCUMENT = "doc"
    AUDIO = "audio"
    VIDEO = "video"
    OTHER_FILE = "file"

    @property
    def label(self) -> str:
        return _CATEGORY_LABELS[self]

    @property
    def nav_glyph_id(self) -> str:
        return _CATEGORY_NAV_GLYPHS[self]


_CATEGORY_LABELS: dict[LogicalCategory, str] = {
    LogicalCategory.ALL: "全部",
    LogicalCategory.TEXT: "文本",
    LogicalCategory.CODE: "代码",
    LogicalCategory.LINK: "链接",
    LogicalCategory.IMAGE: "图片",
    LogicalCategory.COLOR: "颜色",
    LogicalCategory.DOCUMENT: "文档",
    LogicalCategory.AUDIO: "音频",
    LogicalCategory.VIDEO: "视频",
    LogicalCategory.OTHER_FILE: "其他文件",
}

_CATEGORY_NAV_GLYPHS: dict[LogicalCategory, str] = {
    LogicalCategory.ALL: "all",
    LogicalCategory.TEXT: "text",
    LogicalCategory.CODE: "lang-unknown",
    LogicalCategory.LINK: "link",
    LogicalCategory.IMAGE: "image",
    LogicalCategory.COLOR: "color",
    LogicalCategory.DOCUMENT: "doc",
    LogicalCategory.AUDIO: "audio",
    LogicalCategory.VIDEO: "video",
    LogicalCategory.OTHER_FILE: "batch",
}

ALL_LOGICAL_CATEGORIES: tuple[LogicalCategory, ...] = tuple(LogicalCategory)
FILTERABLE_LOGICAL_CATEGORIES: tuple[LogicalCategory, ...] = (
    LogicalCategory.TEXT,
    LogicalCategory.CODE,
    LogicalCategory.LINK,
    LogicalCategory.IMAGE,
    LogicalCategory.COLOR,
    LogicalCategory.DOCUMENT,
    LogicalCategory.AUDIO,
    LogicalCategory.VIDEO,
    LogicalCategory.OTHER_FILE,
)


class ContentFamily(Enum):
    TEXT = "text"
    CODE = "code"
    IMAGE = "image"
    COLOR = "color"
    LINK = "link"
    DOCUMENT = "document"
    AUDIO = "audio"
    VIDEO = "video"
    ARCHIVE = "archive"
    COLLECTION = "collection"
    FILE = "file"


@dataclass(frozen=True)
class LanguageDescriptor:
    id: str
    display_name: str
    monogram: str
    color_hex: str


@dataclass(frozen=True)
class ContentIdentity:
    family: ContentFamily
    subtype: str
    language: Optional[str]
    confidence: str  # "confirmed" | "probable" | "unknown"
    glyph_id: str
    display_name: str
    logical_category: LogicalCategory
    renderer_id: Optional[str]
    preview_availability: str  # "ready" | "loading" | "unsupported" | "missing" | "locked" | "error"
    light_color_hex: str

    def tint_color(self, is_dark: bool) -> ColorRGBA:
        base = V15Color.hex(self.light_color_hex)
        if is_dark:
            # `.dark .v14-glyph { color: color-mix(in srgb, var(--glyph) 77%, #e9f4ff) }`
            return V15Color.mix(base, V15Color.hex("#e9f4ff"), 0.23)
        return base


# Exact V14 language registry (47 languages + unknown) from `paste-lumen-v15.html` line 693
_LANGUAGE_SPECS: tuple[tuple[str, str, str, str], ...] = (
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
    ("unknown", "未知语言", "<>", "#7e8a9c"),
)

LANGUAGES: dict[str, LanguageDescriptor] = {
    lid: LanguageDescriptor(id=lid, display_name=name, monogram=mono, color_hex=hex_c)
    for lid, name, mono, hex_c in _LANGUAGE_SPECS
}

_EXT_TO_LANG: dict[str, str] = {
    "js": "js", "mjs": "js", "cjs": "js",
    "ts": "ts", "mts": "ts", "cts": "ts",
    "jsx": "jsx", "tsx": "tsx",
    "go": "go",
    "php": "php",
    "py": "py", "pyw": "py",
    "rs": "rs",
    "sql": "sql",
    "sh": "sh", "bash": "sh", "shell": "sh",
    "zsh": "zsh", "fish": "fish",
    "json": "json", "jsonl": "json",
    "css": "css", "scss": "css", "less": "css",
    "yaml": "yaml", "yml": "yaml",
    "html": "html", "htm": "html",
    "svg": "svg",
    "md": "md", "markdown": "md",
    "xml": "xml", "plist": "xml",
    "java": "java",
    "cpp": "cpp", "cc": "cpp", "cxx": "cpp", "hpp": "cpp", "hxx": "cpp",
    "c": "c", "h": "c",
    "cs": "cs",
    "rb": "rb",
    "swift": "swift",
    "kt": "kt", "kts": "kt",
    "dart": "dart",
    "lua": "lua",
    "r": "r",
    "ps1": "ps1", "psm1": "ps1",
    "bat": "bat", "cmd": "bat",
    "toml": "toml",
    "ini": "ini", "conf": "ini", "cfg": "ini", "env": "ini",
    "vue": "vue",
    "svelte": "svelte",
    "scala": "scala",
    "ex": "ex", "exs": "ex",
    "hs": "hs",
    "zig": "zig",
    "pl": "pl", "pm": "pl", "raku": "pl",
    "proto": "proto",
    "graphql": "graphql", "gql": "graphql",
    "diff": "diff", "patch": "diff",
}

_LANG_ALIASES: dict[str, str] = {
    "javascript": "js",
    "typescript": "ts",
    "python": "py",
    "rust": "rs",
    "golang": "go",
    "bash": "sh",
    "shell": "sh",
    "powershell": "ps1",
    "ruby": "rb",
    "csharp": "cs",
    "c++": "cpp",
    "c#": "cs",
    "markdown": "md",
    "kotlin": "kt",
    "yml": "yaml",
    "htm": "html",
    "dockerfile": "docker",
    "makefile": "make",
    "gnumakefile": "make",
    "gql": "graphql",
    "patch": "diff",
}

_PDF_EXTS = frozenset({"pdf"})
_WORD_EXTS = frozenset({"doc", "docx", "odt", "rtf"})
_SHEET_EXTS = frozenset({"xls", "xlsx", "ods"})
_SLIDE_EXTS = frozenset({"ppt", "pptx", "odp", "key"})
_CSV_EXTS = frozenset({"csv", "tsv"})
_AUDIO_EXTS = frozenset({"mp3", "wav", "flac", "aac", "m4a", "ogg", "opus", "aiff", "aif", "wma"})
_VIDEO_EXTS = frozenset({"mp4", "mov", "webm", "mkv", "avi", "m4v"})
_IMAGE_EXTS = frozenset({"png", "jpg", "jpeg", "webp", "gif", "bmp", "tif", "tiff", "heic", "avif", "ico", "icns"})
_ARCHIVE_EXTS = frozenset({"zip", "rar", "7z", "tar", "gz", "bz2", "xz", "tgz"})
_FONT_EXTS = frozenset({"ttf", "otf", "woff", "woff2"})
_DB_EXTS = frozenset({"db", "sqlite", "sqlite3", "mdb"})
_PKG_EXTS = frozenset({"dmg", "pkg", "exe", "msi", "appimage", "deb", "rpm", "apk", "flatpak", "snap"})
_PLAIN_TEXT_EXTS = frozenset({"txt", "log"})

_MIME_TO_LANG: dict[str, str] = {
    "application/json": "json",
    "text/json": "json",
    "application/ld+json": "json",
    "application/javascript": "js",
    "text/javascript": "js",
    "application/x-javascript": "js",
    "application/typescript": "ts",
    "text/typescript": "ts",
    "text/x-typescript": "ts",
    "text/css": "css",
    "text/html": "html",
    "image/svg+xml": "svg",
    "application/xml": "xml",
    "text/xml": "xml",
    "application/sql": "sql",
    "text/sql": "sql",
    "text/x-sql": "sql",
    "application/x-yaml": "yaml",
    "application/yaml": "yaml",
    "text/yaml": "yaml",
    "text/x-yaml": "yaml",
    "text/markdown": "md",
    "text/x-markdown": "md",
    "application/x-sh": "sh",
    "text/x-shellscript": "sh",
    "application/x-shellscript": "sh",
    "text/x-python": "py",
    "application/x-python-code": "py",
    "text/x-go": "go",
    "text/x-csharp": "cs",
    "text/x-rustsrc": "rs",
    "text/x-java-source": "java",
    "text/x-c": "c",
    "text/x-c++": "cpp",
    "text/x-php": "php",
    "application/x-httpd-php": "php",
    "text/x-diff": "diff",
    "text/x-patch": "diff",
}

# High-confidence structural regexes (§18.1: never misclassify chat prose as code)
_RE_SHEBANG_BASH = re.compile(r"^#![^\n]*(?:bash|/sh\b|\benv\s+sh\b)", re.M)
_RE_SHEBANG_ZSH = re.compile(r"^#![^\n]*zsh\b", re.M)
_RE_SHEBANG_FISH = re.compile(r"^#![^\n]*fish\b", re.M)
_RE_SHEBANG_PY = re.compile(r"^#![^\n]*python", re.M)
_RE_SHEBANG_NODE = re.compile(r"^#![^\n]*\bnode\b", re.M)
_RE_PHP = re.compile(r"^\s*<\?php\b|\bnamespace\s+\w+\\\w+")
_RE_GO_PKG = re.compile(r"^\s*package\s+\w+", re.M)
_RE_GO_FUNC = re.compile(r"^\s*func\s+(?:\([^)]+\)\s*)?[A-Za-z_]\w*\s*\(", re.M)
_RE_RUST = re.compile(r"\b(?:pub\s+)?(?:async\s+)?fn\s+\w+\s*\(|\buse\s+\w+::")
_RE_SQL = re.compile(
    r'^\s*(?:'
    r'SELECT\s+(?:\*|(?:DISTINCT\s+)?[A-Za-z_"`\[][\w.*"`\[\],()\s]{0,180}?)\s+FROM\s+'
    r'(?!(?:the|your|this|our|a|an|my|their|his|her)\b)[`"\[]?[A-Za-z_][\w.]*'
    r'|INSERT\s+INTO\s+[`"\[]?[A-Za-z_][\w.]*'
    r'|CREATE\s+(?:OR\s+REPLACE\s+)?(?:TABLE|VIEW|INDEX|DATABASE|FUNCTION)\s+[`"\[]?[A-Za-z_][\w.]*'
    r'|UPDATE\s+[`"\[]?[A-Za-z_][\w.]*\s+SET\s+[`"\[]?[A-Za-z_]'
    r'|DELETE\s+FROM\s+[`"\[]?[A-Za-z_][\w.]*'
    r'|ALTER\s+TABLE\s+[`"\[]?[A-Za-z_][\w.]*'
    r'|DROP\s+TABLE\s+[`"\[]?[A-Za-z_][\w.]*'
    r'|WITH\s+[A-Za-z_]\w*\s+AS\s*\('
    r')',
    re.I | re.M,
)
_RE_TRUNCATED_JSON = re.compile(r'^(?:\{\s*"[^"\r\n]{1,64}"\s*:|\[\s*\{\s*"[^"\r\n]{1,64}"\s*:)')
_RE_PY = re.compile(
    r"^\s*(?:async\s+)?def\s+\w+\s*\([^)]*\)\s*(?:->\s*[^:\n]+)?\s*:|"
    r"^\s*from\s+[A-Za-z0-9_.]+\s+import\s+[A-Za-z0-9_*]+",
    re.M,
)
_RE_PY_IMPORT = re.compile(r"^\s*import\s+[A-Za-z_][A-Za-z0-9_.]*(?:\s+as\s+\w+)?\s*$", re.M)
_RE_PY_BODY = re.compile(
    r"^\s*(?:def\s+\w+\s*\(|class\s+\w+|for\s+\w[\w,\s]*\s+in\s+|if\s+__name__\s*==)",
    re.M,
)
_RE_SH = re.compile(r"^\s*(?:set\s+-[euo]+|export\s+[A-Z_][A-Z0-9_]*=|for\s+\w+\s+in\s+.+;\s*do\b)", re.M)
_RE_SH_CMD_LINE = re.compile(
    r"^\s*(?:sudo|git|docker|kubectl|npm|pnpm|yarn|pip3?|python3?|curl|wget|chmod|chown|mkdir|rm|cp|mv|cd|pkill|systemctl|brew|apt|dotnet|cargo|go\s+(?:run|build|test|mod|get))\s+\S+",
    re.M,
)
_RE_SWIFT = re.compile(
    r"^\s*import\s+(?:AppKit|Foundation|SwiftUI|UIKit|CoreGraphics|QuartzCore)\b|"
    r"^\s*(?:final\s+|public\s+|private\s+|internal\s+)?(?:struct|class|enum|protocol)\s+[A-Z]\w*[^{]*\{|"
    r"^\s*(?:public\s+|private\s+|override\s+|static\s+)?func\s+\w+\s*\([^)]*\)\s*(?:->|\{)",
    re.M,
)
_RE_TS = re.compile(r"\b(?:interface\s+[A-Z]\w*\s*\{|type\s+[A-Z]\w*\s*=)|\b\w+\s*:\s*(?:string|number|boolean|Promise<)\b")
_RE_JS = re.compile(
    r"^\s*(?:export\s+)?(?:async\s+)?function\s+\w+\s*\(|"
    r"^\s*(?:export\s+)?(?:const|let)\s+\w+\s*=\s*(?:async\s*)?(?:\([^)]*\)\s*=>|\{|\[|new\s+)",
    re.M,
)
_RE_CSS = re.compile(
    r"^\s*(?:transition|background|color|display|font-size|will-change|grid-template-columns|margin|padding)\s*:\s*[^;\n]+;",
    re.M,
)
_RE_SVG = re.compile(r"^\s*<svg\b", re.I)
_RE_HTML = re.compile(r"^\s*(?:<!doctype\s+html|<html\b)", re.I)
_RE_HTML_FRAG = re.compile(
    r"^\s*<(?:div|span|section|article|main|header|footer|nav|button|form|table|ul|ol|p|h[1-6]|script|style|template)\b[^>]*>[\s\S]*</[a-zA-Z][\w-]*>\s*$",
    re.I,
)
_RE_XML = re.compile(r"^\s*<\?xml\b", re.I)
_RE_MD_HEAD = re.compile(r"^\s*#\s+\S", re.M)
_RE_MD_SEC = re.compile(r"\n\s*(?:##\s|\*\*|```)")
_RE_C_INC = re.compile(r"^\s*#include\s*<[^>]+>", re.M)
_RE_CPP = re.compile(r"\bstd::|\bnamespace\s+\w+")
_RE_YAML_KEY = re.compile(r"^[a-zA-Z_][\w-]*:\s*$", re.M)
_RE_YAML_IND = re.compile(r"^\s{2,}[a-zA-Z_][\w-]*:\s+\S", re.M)
_RE_YAML_FLAT_LINE = re.compile(r"^[a-zA-Z_][\w.-]*:\s+(?:[^\s#].*)$", re.M)
_RE_JAVA = re.compile(r"^\s*public\s+(?:final\s+)?class\s+[A-Z]\w*\s*\{", re.M)
_RE_JAVA_STRONG = re.compile(r"^\s*(?:public|private|protected)\s+(?:static\s+)?(?:final\s+)?class\s+[A-Z]\w*", re.M)
_RE_CS = re.compile(r"^\s*using\s+System(?:\.\w+)*;|public\s+class\s+[A-Z]\w*.*\{\s*get;", re.M)
_RE_KT = re.compile(r"^\s*data\s+class\s+[A-Z]\w*\s*\(|^\s*fun\s+\w+\s*\([^)]*\)\s*(?:=|\{)", re.M)
_RE_RB = re.compile(r"^\s*def\s+\w+(?:\([^)]*\))?\s*\n[\s\S]*\n\s*end\s*$", re.M)
_RE_DART = re.compile(r"^\s*import\s+'package:[^']+';|^\s*class\s+[A-Z]\w*\s+extends\s+(?:Stateless|Stateful)Widget\b", re.M)
_RE_LUA = re.compile(r"^\s*local\s+function\s+\w+\s*\(|^\s*function\s+[\w.:]+\s*\([^)]*\)\s*\n[\s\S]*\n\s*end\b", re.M)
_RE_DOCKER = re.compile(
    r"^\s*FROM\s+[A-Za-z0-9._:/-]+\s*(?:AS\s+\w+)?\s*\n[\s\S]*^\s*(?:RUN|COPY|ADD|WORKDIR|CMD|ENTRYPOINT|ENV|EXPOSE)\s+",
    re.M,
)
_RE_MAKE = re.compile(r"^\s*\.PHONY\s*:|^[A-Za-z0-9_.-]+\s*:\s*[^\n]*\n\t\S", re.M)
_RE_GQL = re.compile(r"^\s*(?:query|mutation|subscription|fragment|schema|type|interface|input|enum)\s+[A-Za-z_]\w*[^{]*\{", re.M)
_RE_DIFF = re.compile(r"^(?:diff\s+--git\s+|---\s+\S+\n\+\+\+\s+\S+|@@\s+-\d+(?:,\d+)?\s+\+\d+(?:,\d+)?\s+@@)", re.M)
_RE_TOML_SEC = re.compile(r"^\s*\[{1,2}[A-Za-z0-9_.-]+\]{1,2}\s*$", re.M)
_RE_TOML_KV = re.compile(r'^\s*[A-Za-z0-9_-]+\s*=\s*(?:"[^"\n]*"|\[|true|false|\d)', re.M)


class V15ContentIdentityRegistry:
    """Single source of truth mapping ClipboardItems and file paths to V15 ContentIdentity."""

    _instance: Optional["V15ContentIdentityRegistry"] = None

    def __init__(self) -> None:
        self._overrides: dict[str, tuple[ContentFamily, Optional[str]]] = {}

    @classmethod
    def shared(cls) -> "V15ContentIdentityRegistry":
        if cls._instance is None:
            cls._instance = cls()
        return cls._instance

    def set_language_override(self, item_id: str, language: str) -> None:
        self._overrides[item_id] = (ContentFamily.CODE, self.normalize_language_id(language))

    def set_family_override(self, item_id: str, family: ContentFamily, language: Optional[str] = None) -> None:
        self._overrides[item_id] = (family, self.normalize_language_id(language) if language else None)

    def clear_override(self, item_id: str) -> None:
        self._overrides.pop(item_id, None)

    def normalize_language_id(self, raw: str) -> str:
        lower = (raw or "").strip().lower()
        if lower in _LANG_ALIASES:
            return _LANG_ALIASES[lower]
        if lower in _EXT_TO_LANG:
            return _EXT_TO_LANG[lower]
        if lower in LANGUAGES:
            return lower
        return "unknown"

    def language_descriptor(self, lang_id: str) -> LanguageDescriptor:
        norm = self.normalize_language_id(lang_id)
        return LANGUAGES.get(norm, LANGUAGES["unknown"])

    def identity_for_category(self, category: LogicalCategory) -> ContentIdentity:
        mapping: dict[LogicalCategory, ContentIdentity] = {
            LogicalCategory.TEXT: self._make_text(),
            LogicalCategory.CODE: self._make_code("unknown"),
            LogicalCategory.LINK: ContentIdentity(
                ContentFamily.LINK, "url", None, "confirmed", "link", "链接",
                LogicalCategory.LINK, "url", "ready", "#368e9c",
            ),
            LogicalCategory.IMAGE: ContentIdentity(
                ContentFamily.IMAGE, "image", None, "confirmed", "image", "图片",
                LogicalCategory.IMAGE, "image", "ready", "#488d9a",
            ),
            LogicalCategory.COLOR: ContentIdentity(
                ContentFamily.COLOR, "hex", None, "confirmed", "color", "颜色",
                LogicalCategory.COLOR, "color", "ready", "#8e73ba",
            ),
            LogicalCategory.DOCUMENT: ContentIdentity(
                ContentFamily.DOCUMENT, "doc", None, "confirmed", "doc", "Word 文档",
                LogicalCategory.DOCUMENT, "office", "ready", "#4b7fbd",
            ),
            LogicalCategory.AUDIO: ContentIdentity(
                ContentFamily.AUDIO, "audio", None, "confirmed", "audio", "音频",
                LogicalCategory.AUDIO, "media", "ready", "#8a65bd",
            ),
            LogicalCategory.VIDEO: ContentIdentity(
                ContentFamily.VIDEO, "video", None, "confirmed", "video", "视频",
                LogicalCategory.VIDEO, "media", "ready", "#657dbf",
            ),
            LogicalCategory.OTHER_FILE: ContentIdentity(
                ContentFamily.COLLECTION, "batch", None, "confirmed", "batch", "文件集合",
                LogicalCategory.OTHER_FILE, "collection", "ready", "#7c79b5",
            ),
        }
        return mapping.get(category, self._make_text())

    def identity(self, item: ClipboardItem) -> ContentIdentity:
        override = self._overrides.get(item.id)
        if override is not None:
            fam, lang = override
            if fam == ContentFamily.CODE:
                return self._make_code(lang or "unknown", confidence="confirmed")
            if fam == ContentFamily.TEXT:
                return self._make_text(confidence="confirmed")

        kind = (item.kind or "text").strip().lower()
        mime = (item.mime or "").strip().lower()
        avail = "ready" if item.materialized else "loading"

        if kind == "image":
            return ContentIdentity(
                family=ContentFamily.IMAGE,
                subtype=self._image_subtype(mime, item.primary_file_path),
                language=None,
                confidence="confirmed",
                glyph_id="image",
                display_name="图片",
                logical_category=LogicalCategory.IMAGE,
                renderer_id="image",
                preview_availability=avail,
                light_color_hex="#488d9a",
            )

        if kind == "link":
            trimmed = item.effective_text.strip()
            has_url = bool(trimmed) and bool(urlparse(trimmed).scheme)
            return ContentIdentity(
                family=ContentFamily.LINK,
                subtype="url",
                language=None,
                confidence="confirmed",
                glyph_id="link",
                display_name="链接",
                logical_category=LogicalCategory.LINK,
                renderer_id="link",
                preview_availability="ready" if has_url else "unsupported",
                light_color_hex="#368e9c",
            )

        if kind == "code":
            trimmed = item.effective_text.strip()
            lang = (
                self.detect_high_confidence_code_language(trimmed)
                or self._resolve_code_language_from_mime(mime)
                or "unknown"
            )
            return self._make_code(lang, confidence="confirmed", availability=avail)

        if kind == "file":
            if len(item.files) > 1:
                return self.identity_for_file_collection(item.files, materialized=item.materialized)
            if item.primary_file_path:
                return self.identity_for_file_path(item.primary_file_path, mime=mime, materialized=item.materialized)
            if mime:
                return self._identity_for_mime(mime, materialized=item.materialized)
            return self._make_unknown_file("unsupported" if item.materialized else "missing")

        # Text / rich clipboard record
        if mime.startswith("image/") and mime != "image/svg+xml":
            return ContentIdentity(
                ContentFamily.IMAGE, self._image_subtype(mime, None), None,
                "confirmed", "image", "图片", LogicalCategory.IMAGE, "image", "ready", "#488d9a",
            )

        trimmed = item.effective_text.strip()
        if trimmed and V15Color.parse_any(trimmed) is not None:
            return ContentIdentity(
                family=ContentFamily.COLOR,
                subtype="hex" if trimmed.startswith("#") else "color",
                language=None,
                confidence="confirmed",
                glyph_id="color",
                display_name="颜色",
                logical_category=LogicalCategory.COLOR,
                renderer_id="color",
                preview_availability="ready",
                light_color_hex="#8e73ba",
            )

        if self._is_single_url(trimmed):
            return ContentIdentity(
                family=ContentFamily.LINK,
                subtype="url",
                language=None,
                confidence="confirmed",
                glyph_id="link",
                display_name="链接",
                logical_category=LogicalCategory.LINK,
                renderer_id="link",
                preview_availability="ready",
                light_color_hex="#368e9c",
            )

        lang = self.detect_high_confidence_code_language(trimmed)
        if lang is not None:
            return self._make_code(lang, confidence="probable")

        mime_lang = self._resolve_code_language_from_mime(mime)
        if mime_lang is not None:
            return self._make_code(mime_lang, confidence="confirmed")

        return self._make_text(confidence="confirmed")

    def logical_category(self, item: ClipboardItem) -> LogicalCategory:
        return self.identity(item).logical_category

    def identity_for_file_collection(self, paths: list[str], materialized: bool = True) -> ContentIdentity:
        clean = [p.strip() for p in paths if p and p.strip()]
        if len(clean) <= 1:
            if clean:
                return self.identity_for_file_path(clean[0], materialized=materialized)
            return self._make_unknown_file("missing")
        avail = "ready" if materialized else "loading"
        children = [self.identity_for_file_path(p, materialized=materialized) for p in clean]
        if all(c.family == ContentFamily.AUDIO for c in children):
            return ContentIdentity(
                ContentFamily.COLLECTION, "musicgroup", None, "confirmed", "musicgroup", "音频集合",
                LogicalCategory.AUDIO, "media", avail, "#936ac3",
            )
        if all(c.family == ContentFamily.IMAGE for c in children):
            return ContentIdentity(
                ContentFamily.COLLECTION, "imagegroup", None, "confirmed", "image", "图片集合",
                LogicalCategory.IMAGE, "image", avail, "#488d9a",
            )
        if all(c.family == ContentFamily.VIDEO for c in children):
            return ContentIdentity(
                ContentFamily.COLLECTION, "videogroup", None, "confirmed", "video", "视频集合",
                LogicalCategory.VIDEO, "media", avail, "#657dbf",
            )
        return ContentIdentity(
            ContentFamily.COLLECTION, "batch", None, "confirmed", "batch", "文件集合",
            LogicalCategory.OTHER_FILE, "collection", avail, "#7c79b5",
        )

    def identity_for_file_path(self, path: str, mime: str = "", materialized: bool = True) -> ContentIdentity:
        raw = (path or "").strip()
        avail = "ready" if materialized else "loading"
        if raw.endswith("/") or (os.path.exists(raw) and os.path.isdir(raw)):
            return ContentIdentity(
                ContentFamily.FILE, "folder", None, "confirmed", "folder", "文件夹",
                LogicalCategory.OTHER_FILE, "folder", avail, "#bd9652",
            )

        name = os.path.basename(raw).lower()
        if name == "dockerfile":
            return self._make_code("docker", confidence="confirmed", availability=avail)
        if name in ("makefile", "gnumakefile"):
            return self._make_code("make", confidence="confirmed", availability=avail)

        ext = Path(name).suffix.lstrip(".").lower()
        if ext in _PDF_EXTS:
            return ContentIdentity(
                ContentFamily.DOCUMENT, "pdf", None, "confirmed", "pdf", "PDF",
                LogicalCategory.DOCUMENT, "pdf", avail, "#c6616c",
            )
        if ext in _WORD_EXTS:
            return ContentIdentity(
                ContentFamily.DOCUMENT, ext, None, "confirmed", "doc", "Word 文档",
                LogicalCategory.DOCUMENT, "office", avail, "#4b7fbd",
            )
        if ext in _SHEET_EXTS:
            return ContentIdentity(
                ContentFamily.DOCUMENT, ext, None, "confirmed", "sheet", "Excel 工作簿",
                LogicalCategory.DOCUMENT, "office", avail, "#398c6e",
            )
        if ext in _CSV_EXTS:
            return ContentIdentity(
                ContentFamily.DOCUMENT, "csv", None, "confirmed", "csv", "CSV 表格",
                LogicalCategory.DOCUMENT, "csv", avail, "#4b957f",
            )
        if ext in _SLIDE_EXTS:
            return ContentIdentity(
                ContentFamily.DOCUMENT, ext, None, "confirmed", "slides", "演示文稿",
                LogicalCategory.DOCUMENT, "office", avail, "#bc7658",
            )
        if ext in _AUDIO_EXTS:
            return ContentIdentity(
                ContentFamily.AUDIO, ext, None, "confirmed", "audio", "音频",
                LogicalCategory.AUDIO, "media", avail, "#8a65bd",
            )
        if ext in _VIDEO_EXTS:
            return ContentIdentity(
                ContentFamily.VIDEO, ext, None, "confirmed", "video", "视频",
                LogicalCategory.VIDEO, "media", avail, "#657dbf",
            )
        if ext in _IMAGE_EXTS:
            return ContentIdentity(
                ContentFamily.IMAGE, ext, None, "confirmed", "image", "图片",
                LogicalCategory.IMAGE, "image", avail, "#488d9a",
            )
        if ext in _ARCHIVE_EXTS:
            return ContentIdentity(
                ContentFamily.ARCHIVE, ext, None, "confirmed", "archive", "压缩包",
                LogicalCategory.OTHER_FILE, "archive", avail if ext == "zip" else "unsupported", "#b38a4f",
            )
        if ext in _FONT_EXTS:
            return ContentIdentity(
                ContentFamily.FILE, ext, None, "confirmed", "font", "字体",
                LogicalCategory.OTHER_FILE, None, "unsupported", "#7b79b5",
            )
        if ext in _DB_EXTS:
            return ContentIdentity(
                ContentFamily.FILE, ext, None, "confirmed", "database", "数据库",
                LogicalCategory.OTHER_FILE, None, "unsupported", "#688ca4",
            )
        if ext in _PKG_EXTS:
            return ContentIdentity(
                ContentFamily.FILE, ext, None, "confirmed", "package", "安装包",
                LogicalCategory.OTHER_FILE, None, "unsupported", "#6d8bb1",
            )
        if ext in _PLAIN_TEXT_EXTS:
            return self._make_text(confidence="confirmed", availability=avail)
        if ext in _EXT_TO_LANG:
            return self._make_code(_EXT_TO_LANG[ext], confidence="confirmed", availability=avail)
        if mime:
            return self._identity_for_mime(mime, materialized=materialized)
        return self._make_unknown_file("unsupported")

    def _identity_for_mime(self, mime: str, materialized: bool = True) -> ContentIdentity:
        m = mime.lower()
        avail = "ready" if materialized else "loading"
        if m == "application/pdf":
            return ContentIdentity(
                ContentFamily.DOCUMENT, "pdf", None, "confirmed", "pdf", "PDF",
                LogicalCategory.DOCUMENT, "pdf", avail, "#c6616c",
            )
        if m.startswith("image/svg"):
            return self._make_code("svg", confidence="confirmed", availability=avail)
        if m.startswith("image/"):
            return ContentIdentity(
                ContentFamily.IMAGE, self._image_subtype(m, None), None, "confirmed", "image", "图片",
                LogicalCategory.IMAGE, "image", avail, "#488d9a",
            )
        if m.startswith("audio/"):
            return ContentIdentity(
                ContentFamily.AUDIO, "audio", None, "confirmed", "audio", "音频",
                LogicalCategory.AUDIO, "media", avail, "#8a65bd",
            )
        if m.startswith("video/"):
            return ContentIdentity(
                ContentFamily.VIDEO, "video", None, "confirmed", "video", "视频",
                LogicalCategory.VIDEO, "media", avail, "#657dbf",
            )
        if "zip" in m or "tar" in m or "compressed" in m or "archive" in m:
            return ContentIdentity(
                ContentFamily.ARCHIVE, "zip" if "zip" in m else "archive", None, "confirmed", "archive", "压缩包",
                LogicalCategory.OTHER_FILE, "archive", avail, "#b38a4f",
            )
        if "json" in m:
            return self._make_code("json", confidence="confirmed", availability=avail)
        if "csv" in m:
            return ContentIdentity(
                ContentFamily.DOCUMENT, "csv", None, "confirmed", "csv", "CSV 表格",
                LogicalCategory.DOCUMENT, "csv", avail, "#4b957f",
            )
        mime_lang = self._resolve_code_language_from_mime(m)
        if mime_lang is not None:
            return self._make_code(mime_lang, confidence="confirmed", availability=avail)
        return self._make_unknown_file("unsupported")

    @staticmethod
    def _resolve_code_language_from_mime(mime: str) -> Optional[str]:
        if not mime:
            return None
        core = mime.split(";", 1)[0].strip().lower()
        return _MIME_TO_LANG.get(core)

    def detect_high_confidence_code_language(self, content: str) -> Optional[str]:
        trimmed = (content or "").strip()
        if len(trimmed) < 6:
            return None
        sample = trimmed[:12000]

        # Single-line or multi-line unambiguous headers / structured formats
        if _RE_SHEBANG_BASH.search(sample):
            return "sh"
        if _RE_SHEBANG_ZSH.search(sample):
            return "zsh"
        if _RE_SHEBANG_FISH.search(sample):
            return "fish"
        if _RE_SHEBANG_PY.search(sample):
            return "py"
        if _RE_SHEBANG_NODE.search(sample):
            return "js"
        if _RE_PHP.search(sample):
            return "php"
        if _RE_SVG.search(sample):
            return "svg"
        if _RE_HTML.search(sample):
            return "html"
        if _RE_XML.search(sample):
            return "xml"
        if _RE_SQL.search(sample):
            return "sql"

        # Valid complete JSON object or array (single-line or multi-line)
        if (sample.startswith("{") and sample.endswith("}")) or (
            sample.startswith("[") and sample.endswith("]")
        ):
            try:
                parsed = json.loads(sample)
                if isinstance(parsed, dict):
                    return "json"
                if isinstance(parsed, list) and parsed and (
                    len(parsed) >= 2
                    or isinstance(parsed[0], (dict, list, str, bool))
                    or parsed[0] is None
                ):
                    return "json"
            except Exception:
                pass

        # Truncated JSON previews (e.g. /items list preview truncated before closing '}')
        if len(sample) >= 12 and _RE_TRUNCATED_JSON.search(sample):
            return "json"

        # Single-line high-confidence declarations (still safe against chat prose)
        if _RE_JAVA_STRONG.search(sample):
            return "java"
        if _RE_GO_FUNC.search(sample) and "{" in sample:
            return "go"
        if _RE_RUST.search(sample):
            return "rs"
        if _RE_TS.search(sample):
            return "ts"
        if _RE_JS.search(sample):
            return "js"
        if _RE_PY.search(sample):
            return "py"
        if _RE_CS.search(sample):
            return "cs"

        # Require multi-line structure for remaining heuristics so prose stays plain text
        if "\n" not in sample:
            return None

        if _RE_DIFF.search(sample):
            return "diff"
        if _RE_DOCKER.search(sample):
            return "docker"
        if _RE_MAKE.search(sample):
            return "make"
        if _RE_C_INC.search(sample):
            return "cpp" if _RE_CPP.search(sample) else "c"
        if _RE_GO_PKG.search(sample) and _RE_GO_FUNC.search(sample):
            return "go"
        if _RE_SWIFT.search(sample):
            return "swift"
        if _RE_PY_IMPORT.search(sample) and _RE_PY_BODY.search(sample):
            return "py"
        if _RE_SH.search(sample) or len(_RE_SH_CMD_LINE.findall(sample)) >= 2:
            return "sh"
        if _RE_KT.search(sample):
            return "kt"
        if _RE_JAVA.search(sample):
            return "java"
        if _RE_DART.search(sample):
            return "dart"
        if _RE_LUA.search(sample):
            return "lua"
        if _RE_RB.search(sample):
            return "rb"
        if _RE_CSS.search(sample):
            return "css"
        if _RE_HTML_FRAG.search(sample):
            return "html"
        if _RE_GQL.search(sample):
            return "graphql"
        if _RE_MD_HEAD.search(sample) and _RE_MD_SEC.search(sample):
            return "md"
        if _RE_TOML_SEC.search(sample) and _RE_TOML_KV.search(sample):
            return "toml"
        if _RE_YAML_KEY.search(sample) and _RE_YAML_IND.search(sample):
            return "yaml"
        if "。" not in sample and len(_RE_YAML_FLAT_LINE.findall(sample)) >= 3:
            return "yaml"
        if "{" in sample and "}" in sample and ";" in sample and Classifier.looks_like_code(sample):
            return "unknown"
        return None

    def _make_code(self, lang: str, confidence: str = "confirmed", availability: str = "ready") -> ContentIdentity:
        desc = self.language_descriptor(lang)
        return ContentIdentity(
            family=ContentFamily.CODE,
            subtype=desc.id,
            language=desc.id,
            confidence=confidence,
            glyph_id=f"lang-{desc.id}",
            display_name=desc.display_name,
            logical_category=LogicalCategory.CODE,
            renderer_id="code",
            preview_availability=availability,
            light_color_hex=desc.color_hex,
        )

    @staticmethod
    def _make_text(confidence: str = "confirmed", availability: str = "ready") -> ContentIdentity:
        return ContentIdentity(
            family=ContentFamily.TEXT,
            subtype="text",
            language=None,
            confidence=confidence,
            glyph_id="text",
            display_name="文本",
            logical_category=LogicalCategory.TEXT,
            renderer_id="text",
            preview_availability=availability,
            light_color_hex="#777eaf",
        )

    @staticmethod
    def _make_unknown_file(availability: str = "unsupported") -> ContentIdentity:
        return ContentIdentity(
            family=ContentFamily.FILE,
            subtype="unknown",
            language=None,
            confidence="unknown",
            glyph_id="unknown",
            display_name="未知文件",
            logical_category=LogicalCategory.OTHER_FILE,
            renderer_id=None,
            preview_availability=availability,
            light_color_hex="#8592a6",
        )

    @staticmethod
    def _image_subtype(mime: str, path: Optional[str]) -> str:
        if path:
            ext = Path(path).suffix.lstrip(".").lower()
            if ext:
                return ext
        if "/" in mime:
            return mime.split("/", 1)[1].split(";", 1)[0].strip() or "png"
        return "png"

    @staticmethod
    def _is_single_url(text: str) -> bool:
        if not text or any(ch.isspace() for ch in text):
            return False
        low = text.lower()
        if not (low.startswith("http://") or low.startswith("https://")):
            return False
        parsed = urlparse(text)
        return bool(parsed.netloc)


class V15SourceAttribution:
    """Linux desktop source app display name & real system icon resolver (§5.1, §5.2, A10).

    Never substitutes a device UUID for an unknown source application.
    """

    UNKNOWN_LABEL = "来源未知"

    _app_index_loaded = False
    _by_key: dict[str, tuple[str, Optional[Gio.Icon]]] = {}

    @classmethod
    def _ensure_index(cls) -> None:
        if cls._app_index_loaded:
            return
        cls._app_index_loaded = True
        try:
            for app in Gio.AppInfo.get_all():
                name = (app.get_display_name() or app.get_name() or "").strip()
                icon = app.get_icon()
                keys: set[str] = set()
                if name:
                    keys.add(name.lower())
                raw_id = (app.get_id() or "").strip()
                if raw_id:
                    keys.add(raw_id.lower())
                    if raw_id.lower().endswith(".desktop"):
                        stem = raw_id[:-8].lower()
                        keys.add(stem)
                        if "." in stem:
                            keys.add(stem.rsplit(".", 1)[-1])
                exe = (app.get_executable() or "").strip()
                if exe:
                    keys.add(os.path.basename(exe).lower())
                for k in keys:
                    if k and k not in cls._by_key:
                        cls._by_key[k] = (name or raw_id, icon)
        except Exception:
            pass

    @classmethod
    def display_name(cls, item: ClipboardItem) -> str:
        raw = (item.source_app or "").strip()
        if not raw or raw == cls.UNKNOWN_LABEL:
            return cls.UNKNOWN_LABEL
        cls._ensure_index()
        low = raw.lower()
        hit = cls._by_key.get(low)
        if hit and hit[0]:
            return hit[0]
        if "." in low and not any(ch.isspace() for ch in low):
            tail = low.rsplit(".", 1)[-1]
            hit2 = cls._by_key.get(tail)
            if hit2 and hit2[0]:
                return hit2[0]
            parts = [p for p in raw.split(".") if p]
            if len(parts) == 2 and parts[1].lower() in ("app", "exe", "desktop"):
                return parts[0]
            if parts:
                return parts[-1]
        return raw

    @classmethod
    def system_icon(cls, item: ClipboardItem) -> Optional[Gio.Icon]:
        raw = (item.source_app or "").strip()
        if not raw or raw == cls.UNKNOWN_LABEL:
            return None
        cls._ensure_index()
        low = raw.lower()
        hit = cls._by_key.get(low)
        if hit and hit[1] is not None:
            return hit[1]
        if "." in low:
            tail = low.rsplit(".", 1)[-1]
            hit2 = cls._by_key.get(tail)
            if hit2 and hit2[1] is not None:
                return hit2[1]
        return None

    @staticmethod
    def resolve_icon_paintable(icon: Gio.Icon, size: int = 16, scale: int = 1) -> Optional[Gtk.IconPaintable]:
        try:
            display = Gdk.Display.get_default()
            if display is None:
                return None
            theme = Gtk.IconTheme.get_for_display(display)
            return theme.lookup_by_gicon(icon, size, max(1, scale), Gtk.TextDirection.NONE, Gtk.IconLookupFlags(0))
        except Exception:
            return None
