import AppKit
import Carbon.HIToolbox

/// A native action descriptor. The registry owns only key matching and conflict
/// validation; callers provide the action so provider/runtime behavior remains
/// outside the shortcut layer.
struct ShortcutDescriptor {
  let id: String
  let label: String
  let shortcut: String
  let enabled: Bool
  /// Global shortcuts use a Carbon hot key and fire from any app. App-local
  /// shortcuts (for example the helper's own settings command) must not steal
  /// the combination from other applications.
  let global: Bool
  let action: () -> Void

  init(id: String, label: String, shortcut: String, enabled: Bool = true, global: Bool = true, action: @escaping () -> Void) {
    self.id = id
    self.label = label
    self.shortcut = shortcut
    self.enabled = enabled
    self.global = global
    self.action = action
  }
}

struct ShortcutConflict {
  let shortcut: String
  let actionIDs: [String]
  let message: String
}

/// Global shortcuts are intentionally represented as descriptors instead of
/// provider-specific branches. A failed monitor registration is observable,
/// but never tears down the translation helper.
final class ShortcutRegistry {
  // The chatShortcut setting is intentionally independent from translation.
  static let defaultTranslationShortcut = "⌘⌥T"
  static let defaultChatShortcut = "⌘⌥C"
  static let defaultClipboardShortcut = "⌘⌥V"
  static let defaultLauncherShortcut = "⌥Space"

  private struct Binding: Hashable {
    let keyCode: UInt16
    let modifiers: NSEvent.ModifierFlags

    static func == (lhs: Binding, rhs: Binding) -> Bool {
      lhs.keyCode == rhs.keyCode && lhs.modifiers.rawValue == rhs.modifiers.rawValue
    }

    func hash(into hasher: inout Hasher) {
      hasher.combine(keyCode)
      hasher.combine(modifiers.rawValue)
    }
  }

  private var descriptors: [ShortcutDescriptor] = []
  private var monitors: [Any] = []
  // Global shortcuts use Carbon hot keys: unlike NSEvent global monitors they
  // do not need Accessibility permission, so a rebuilt helper keeps working
  // instead of silently losing every shortcut until the user re-grants it.
  private struct Registration {
    let ref: EventHotKeyRef
    let id: UInt32
    var owner: String
  }
  private var registered: [Binding: Registration] = [:]
  private var hotKeyActions: [UInt32: () -> Void] = [:]
  private var hotKeyHandler: EventHandlerRef?
  private var nextHotKeyID: UInt32 = 1
  private let hotKeySignature: OSType
  private(set) var conflicts: [ShortcutConflict] = []
  private(set) var registrationError: String?
  private let status: (String) -> Void

  init(signature: OSType = 0x41494854, status: @escaping (String) -> Void = { _ in }) {
    self.hotKeySignature = signature
    self.status = status
  }

  @discardableResult
  func register(_ next: [ShortcutDescriptor]) -> Bool {
    monitors.forEach { NSEvent.removeMonitor($0) }
    monitors.removeAll()
    descriptors = next
    conflicts = conflictsFor(next)
    if !conflicts.isEmpty {
      let message = conflicts.map(\.message).joined(separator: "；")
      registrationError = message
      status(message)
    } else {
      registrationError = nil
    }
    let invalid = next.filter { $0.enabled && binding(for: $0.shortcut) == nil }
    if !invalid.isEmpty {
      registrationError = "快捷键无效：\(invalid.map { $0.label }.joined(separator: "、"))"
      status(registrationError!)
    }

    let active = next.filter { $0.enabled && binding(for: $0.shortcut) != nil && !isConflicted($0) }
    installHotKeyHandlerIfNeeded()
    let localDescriptors = active.filter { !$0.global }
    if !localDescriptors.isEmpty {
      // App-local shortcuts only apply while this process is frontmost, so a
      // plain local monitor is the right scope (and never steals keys from
      // other applications).
      if let monitor = NSEvent.addLocalMonitorForEvents(matching: [.keyDown], handler: { [weak self] event in
        guard let self else { return event }
        if let descriptor = localDescriptors.first(where: { self.matches(event, descriptor: $0) }) {
          descriptor.action()
          return nil
        }
        return event
      }) {
        monitors.append(monitor)
      }
    }
    let liveIDs = Set(next.filter { $0.global && $0.enabled }.map(\.id))
    var keep = Set<Binding>()
    var failures: [String] = []
    let reserved = systemShortcuts()
    for descriptor in active where descriptor.global {
      guard let binding = binding(for: descriptor.shortcut) else { continue }
      if reserved.contains(binding) {
        failures.append("\(descriptor.label) 的 \(descriptor.shortcut) 已由系统设置占用")
        continue
      }
      if let entry = registered[binding] {
        hotKeyActions[entry.id] = descriptor.action
        registered[binding]?.owner = descriptor.id
        keep.insert(binding)
        continue
      }
      var ref: EventHotKeyRef?
      let id = nextHotKeyID
      let status = RegisterEventHotKey(UInt32(binding.keyCode), carbonModifiers(binding.modifiers),
        EventHotKeyID(signature: hotKeySignature, id: id), GetApplicationEventTarget(), UInt32(kEventHotKeyExclusive), &ref)
      if status == noErr, let ref {
        registered[binding] = Registration(ref: ref, id: id, owner: descriptor.id)
        hotKeyActions[id] = descriptor.action
        nextHotKeyID += 1
        keep.insert(binding)
      } else {
        failures.append("\(descriptor.label) · \(descriptor.shortcut) 无法注册（\(status)）")
      }
    }
    let assigned = Set(keep.compactMap { registered[$0]?.owner })
    for (binding, entry) in Array(registered) where !keep.contains(binding) {
      if liveIDs.contains(entry.owner) && !assigned.contains(entry.owner) && !reserved.contains(binding) { continue }
      UnregisterEventHotKey(entry.ref)
      hotKeyActions.removeValue(forKey: entry.id)
      registered.removeValue(forKey: binding)
    }
    if !failures.isEmpty {
      let message = ([registrationError].compactMap { $0 } + failures).joined(separator: "；")
      registrationError = message
      status(message)
    }
    // Carbon hot keys also fire while the helper itself is frontmost, so no
    // extra local monitor is installed.
    return registrationError == nil
  }

  private func installHotKeyHandlerIfNeeded() {
    guard hotKeyHandler == nil else { return }
    var eventType = EventTypeSpec(eventClass: OSType(kEventClassKeyboard), eventKind: UInt32(kEventHotKeyPressed))
    let userData = Unmanaged.passUnretained(self).toOpaque()
    InstallEventHandler(GetApplicationEventTarget(), { _, event, userData -> OSStatus in
      guard let event, let userData else { return OSStatus(eventNotHandledErr) }
      var hotKeyID = EventHotKeyID()
      let status = GetEventParameter(
        event,
        EventParamName(kEventParamDirectObject),
        EventParamType(typeEventHotKeyID),
        nil,
        MemoryLayout<EventHotKeyID>.size,
        nil,
        &hotKeyID
      )
      guard status == noErr else { return status }
      let registry = Unmanaged<ShortcutRegistry>.fromOpaque(userData).takeUnretainedValue()
      guard hotKeyID.signature == registry.hotKeySignature else { return OSStatus(eventNotHandledErr) }
      registry.fireHotKey(hotKeyID.id)
      return noErr
    }, 1, &eventType, userData, &hotKeyHandler)
  }

  private func fireHotKey(_ id: UInt32) {
    hotKeyActions[id]?()
  }

  private func systemShortcuts() -> Set<Binding> {
    var values: Unmanaged<CFArray>?
    guard CopySymbolicHotKeys(&values) == noErr,
          let rows = values?.takeRetainedValue() as? [[String: Any]] else { return [] }
    return Set(rows.compactMap { row in
      guard row["kHISymbolicHotKeyEnabled"] as? Bool == true,
            let code = row["kHISymbolicHotKeyCode"] as? NSNumber,
            let mask = row["kHISymbolicHotKeyModifiers"] as? NSNumber else { return nil }
      let raw = mask.uint32Value
      var flags: NSEvent.ModifierFlags = []
      if raw & UInt32(cmdKey) != 0 { flags.insert(.command) }
      if raw & UInt32(optionKey) != 0 { flags.insert(.option) }
      if raw & UInt32(controlKey) != 0 { flags.insert(.control) }
      if raw & UInt32(shiftKey) != 0 { flags.insert(.shift) }
      return Binding(keyCode: code.uint16Value, modifiers: flags)
    })
  }

  private func carbonModifiers(_ flags: NSEvent.ModifierFlags) -> UInt32 {
    var result: UInt32 = 0
    if flags.contains(.command) { result |= UInt32(cmdKey) }
    if flags.contains(.option) { result |= UInt32(optionKey) }
    if flags.contains(.control) { result |= UInt32(controlKey) }
    if flags.contains(.shift) { result |= UInt32(shiftKey) }
    return result
  }

  func unregister() {
    monitors.forEach { NSEvent.removeMonitor($0) }
    monitors.removeAll()
    registered.values.forEach { UnregisterEventHotKey($0.ref) }
    registered.removeAll()
    hotKeyActions.removeAll()
    if let hotKeyHandler {
      RemoveEventHandler(hotKeyHandler)
      self.hotKeyHandler = nil
    }
    nextHotKeyID = 1
  }

  func update(_ next: [ShortcutDescriptor]) -> Bool { register(next) }

  func owns(_ shortcut: String, action: String) -> Bool {
    guard let binding = binding(for: shortcut) else { return false }
    return registered[binding]?.owner == action
  }

  private func isConflicted(_ descriptor: ShortcutDescriptor) -> Bool {
    conflicts.contains { $0.actionIDs.contains(descriptor.id) }
  }

  private func conflictsFor(_ values: [ShortcutDescriptor]) -> [ShortcutConflict] {
    var grouped: [Binding: [ShortcutDescriptor]] = [:]
    for descriptor in values where descriptor.enabled {
      guard let binding = binding(for: descriptor.shortcut) else { continue }
      grouped[binding, default: []].append(descriptor)
    }
    return grouped.values.filter { $0.count > 1 }.map { descriptors in
      let ids = descriptors.map { $0.id }
      let shortcut = descriptors.map { $0.shortcut }.joined(separator: " / ")
      return ShortcutConflict(shortcut: shortcut, actionIDs: ids, message: "快捷键冲突：\(descriptors.map { $0.label }.joined(separator: "、"))")
    }
  }

  private func matches(_ event: NSEvent, descriptor: ShortcutDescriptor) -> Bool {
    guard let expected = binding(for: descriptor.shortcut), event.keyCode == expected.keyCode else { return false }
    let relevant: NSEvent.ModifierFlags = [.command, .option, .control, .shift]
    return event.modifierFlags.intersection(relevant) == expected.modifiers
  }

  private func binding(for value: String) -> Binding? {
    let normalized = value.trimmingCharacters(in: .whitespacesAndNewlines)
    guard !normalized.isEmpty else { return nil }
    var modifiers: NSEvent.ModifierFlags = []
    var key = ""
    for scalar in normalized.unicodeScalars {
      switch scalar {
      case "⌘": modifiers.insert(.command)
      case "⌥": modifiers.insert(.option)
      case "⌃": modifiers.insert(.control)
      case "⇧": modifiers.insert(.shift)
      default: key.append(String(scalar))
      }
    }
    let tokens = key.lowercased().split(separator: "+", omittingEmptySubsequences: false)
      .map { $0.trimmingCharacters(in: .whitespaces) }
    guard let keyToken = tokens.last, let keyCode = keyCode(for: keyToken) else { return nil }
    for token in tokens.dropLast() {
      switch token {
      case "cmd", "command", "meta": modifiers.insert(.command)
      case "alt", "option", "opt": modifiers.insert(.option)
      case "ctrl", "control": modifiers.insert(.control)
      case "shift": modifiers.insert(.shift)
      default: return nil
      }
    }
    guard !modifiers.isEmpty else { return nil }
    return Binding(keyCode: keyCode, modifiers: modifiers)
  }

  private func keyCode(for value: String) -> UInt16? {
    let codes: [String: UInt16] = [
      "a": 0, "s": 1, "d": 2, "f": 3, "h": 4, "g": 5, "z": 6, "x": 7, "c": 8,
      "v": 9, "b": 11, "q": 12, "w": 13, "e": 14, "r": 15, "y": 16, "t": 17,
      "1": 18, "2": 19, "3": 20, "4": 21, "6": 22, "5": 23, "=": 24, "9": 25,
      "7": 26, "-": 27, "8": 28, "0": 29, "]": 30, "o": 31, "u": 32, "[": 33,
      "i": 34, "p": 35, "l": 37, "j": 38, "k": 40, ",": 43, "n": 45, "m": 46,
      "space": 49
    ]
    return codes[value]
  }
}
