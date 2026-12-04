namespace AihLumenClipboard;

internal readonly record struct GlobalChord(uint Modifiers, uint Key)
{
    public static bool TryParse(string text, out GlobalChord chord)
    {
        chord = default;
        if (string.IsNullOrWhiteSpace(text)) return false;
        var parts = text.Replace("⌘", "Win+").Replace("⌥", "Alt+")
            .Replace("⌃", "Ctrl+").Replace("⇧", "Shift+")
            .Split('+', StringSplitOptions.TrimEntries);
        uint mods = 0;
        foreach (var part in parts[..^1])
        {
            uint flag = part.ToLowerInvariant() switch
            {
                "alt" or "opt" or "option" => 1,
                "ctrl" or "control" => 2,
                "shift" => 4,
                "win" or "cmd" or "command" or "super" => 8,
                _ => 0
            };
            if (flag == 0 || (mods & flag) != 0) return false;
            mods |= flag;
        }
        if (mods == 0) return false;
        var key = parts[^1].ToUpperInvariant();
        uint vk;
        if (key == "SPACE") vk = 0x20;
        else if (key.Length == 1 && char.IsAsciiLetterOrDigit(key[0])) vk = key[0];
        else if (key.StartsWith("F") && int.TryParse(key.AsSpan(1), out int index) && index is >= 1 and <= 24)
            vk = (uint)(0x70 + index - 1);
        else return false;
        chord = new(mods, vk);
        return true;
    }

    public static string Error(string shortcut, int code) => code switch
    {
        87 => $"快捷键 {shortcut} 格式无效",
        1409 => $"快捷键 {shortcut} 已被系统或其他操作占用",
        _ => $"无法注册快捷键 {shortcut}（Windows 错误 {code}）"
    };
}
