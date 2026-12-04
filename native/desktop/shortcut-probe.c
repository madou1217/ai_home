#include <Carbon/Carbon.h>
#include <ctype.h>
#include <stdio.h>
#include <string.h>

// Carbon accepts a nonexclusive registration even when another process owns
// the exclusive hotkey. Probe before handing the binding to Electron or Tauri.
static int key_code(const char *name) {
  static const char *keys[] = {"a","s","d","f","h","g","z","x","c","v","","b","q","w","e","r","y","t",
    "1","2","3","4","6","5","=","9","7","-","8","0","]","o","u","[","i","p","","l","j","'","k",";","\\",",","/","n","m",".","","space"};
  for (size_t i = 0; i < sizeof(keys)/sizeof(*keys); ++i)
    if (keys[i][0] && !strcmp(name, keys[i])) return (int)i;
  static const int functions[] = {122,120,99,118,96,97,98,100,101,109,103,111,105,107,113,106,64,79,80,90};
  unsigned n; char trailing;
  if (sscanf(name, "f%u%c", &n, &trailing) == 1 && n >= 1 && n <= 20) return functions[n-1];
  return -1;
}

static int system_owns(int key, UInt32 mods) {
  CFArrayRef keys = NULL;
  if (CopySymbolicHotKeys(&keys) != noErr || !keys) return 0;
  int used = 0;
  for (CFIndex i = 0; i < CFArrayGetCount(keys) && !used; ++i) {
    CFDictionaryRef row = CFArrayGetValueAtIndex(keys, i);
    if (CFDictionaryGetValue(row, kHISymbolicHotKeyEnabled) != kCFBooleanTrue) continue;
    CFNumberRef code = CFDictionaryGetValue(row, kHISymbolicHotKeyCode);
    CFNumberRef mask = CFDictionaryGetValue(row, kHISymbolicHotKeyModifiers);
    int c = -1, m = 0;
    if (code && mask && CFNumberGetValue(code,kCFNumberIntType,&c) && CFNumberGetValue(mask,kCFNumberIntType,&m))
      used = c == key && (m & (cmdKey|controlKey|optionKey|shiftKey)) == (int)mods;
  }
  CFRelease(keys);
  return used;
}

int aih_shortcut_probe(const char *value) {
  char text[96];
  if (!value || strlen(value) >= sizeof(text)) return 2;
  strcpy(text, value);
  for (char *s = text; *s; ++s) *s = (char)tolower((unsigned char)*s);
  char *word = text, *end;
  UInt32 mods = 0;
  while ((end = strchr(word, '+'))) {
    *end = 0;
    if (!strcmp(word,"ctrl") || !strcmp(word,"control")) mods |= controlKey;
    else if (!strcmp(word,"cmd") || !strcmp(word,"super") || !strcmp(word,"command") || !strcmp(word,"meta")) mods |= cmdKey;
    else if (!strcmp(word,"alt") || !strcmp(word,"option")) mods |= optionKey;
    else if (!strcmp(word,"shift")) mods |= shiftKey;
    else return 2;
    word = end+1;
  }
  int key = key_code(word);
  if (key < 0 || !mods) return 2;
  if (system_owns(key, mods)) return 1;
  EventHotKeyRef ref = NULL;
  EventHotKeyID id = {0x41494850, 1};
  OSStatus result = RegisterEventHotKey((UInt32)key, mods, id, GetApplicationEventTarget(), kEventHotKeyExclusive, &ref);
  if (result != noErr || !ref) return 1;
  UnregisterEventHotKey(ref);
  return 0;
}
#ifdef AIH_SHORTCUT_PROBE_CLI
int main(int argc, char **argv) { return argc == 2 ? aih_shortcut_probe(argv[1]) : 2; }
#endif
