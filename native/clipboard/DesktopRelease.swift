import AppKit

/// The launcher and translation panel live in the same signed bundle.
final class DesktopRelease: NSObject {
  static let shared = DesktopRelease()
  private let bundle = Bundle.main
  private var checking = false
  private var foregroundCheck = false
  private var displayName = "Lumen"
  private var version: String { bundle.object(forInfoDictionaryKey: "CFBundleShortVersionString") as? String ?? "" }
  private var standalone: Bool { bundle.bundleIdentifier == "com.meadeo.aihome" }
  private var channel: String { standalone ? "lumen-macos" : "desktop-macos" }
  private var distribution: String? { bundle.object(forInfoDictionaryKey: "AIHDistributionVersion") as? String }

  func button(_ name: String) -> NSButton {
    let button = NSButton(title: "关于与更新", target: self, action: #selector(fromButton(_:)))
    button.identifier = NSUserInterfaceItemIdentifier(name)
    button.toolTip = "关于 \(name) · \(version)"
    return button
  }
  @objc private func fromButton(_ button: NSButton) { about(button.identifier?.rawValue ?? "AI Home") }
  func menuItem(_ name: String) -> NSMenuItem {
    let item = NSMenuItem(title: "关于 \(name) 与更新…", action: #selector(fromMenu(_:)), keyEquivalent: "")
    item.target = self
    item.representedObject = name
    return item
  }
  @objc private func fromMenu(_ item: NSMenuItem) { about(item.representedObject as? String ?? "AI Home") }

  func about(_ name: String) {
    displayName = name
    let alert = NSAlert()
    alert.messageText = name
    let build = bundle.object(forInfoDictionaryKey: "CFBundleVersion") as? String ?? ""
    alert.informativeText = "版本 \(version)　·　构建 \(build)" + (distribution.map { "\nAIH 套件 \($0)" } ?? "")
    alert.addButton(withTitle: "检查更新")
    alert.addButton(withTitle: "关闭")
    if distribution != nil { alert.addButton(withTitle: "AIH 套件更新") }
    NSApp.activate(ignoringOtherApps: true)
    let answer = alert.runModal()
    if answer == .alertFirstButtonReturn { check(manual: true) }
    if answer == .alertThirdButtonReturn {
      if var url = URLComponents(string: LumenLocalConfigLoader.resolve().origin), ["https","http"].contains(url.scheme) {
        url.path = "/ui/server-setup"; url.fragment = "distribution-update"
        if let target = url.url { NSWorkspace.shared.open(target) }
      }
    }
  }
  func start(_ name: String) {
    displayName = name
    let last = UserDefaults.standard.double(forKey: "release.checked." + channel)
    if Date().timeIntervalSince1970 - last >= 21600 { check(manual: false) }
  }
  private struct Release: Decodable {
    struct Asset: Decodable { let name: String; let state: String; let size: Int }
    let tag_name: String
    let draft: Bool
    let prerelease: Bool
    let assets: [Asset]
  }
  private func check(manual: Bool) {
    foregroundCheck = foregroundCheck || manual
    guard !checking else { return }
    checking = true
    let prefix = channel + "-v"
    let product = standalone ? "Lumen" : "AIH-Desktop"
    #if arch(arm64)
    let suffix = "macOS-arm64.zip"
    #else
    let suffix = "macOS-x64.zip"
    #endif
    Task {
      var newest: String?
      var result = "GitHub 暂无适用于此 Mac 的正式安装包"
      do {
        var page = 1
        while true {
          let url = URL(string: "https://api.github.com/repos/madou1217/ai_home/releases?per_page=100&page=\(page)")!
          var request = URLRequest(url: url, timeoutInterval: 15)
          request.setValue("AIH-Desktop", forHTTPHeaderField: "User-Agent")
          let (data, response) = try await URLSession.shared.data(for: request)
          guard (response as? HTTPURLResponse)?.statusCode == 200 else { throw URLError(.badServerResponse) }
          let rows = try JSONDecoder().decode([Release].self, from: data)
          for row in rows where !row.draft && !row.prerelease && row.tag_name.hasPrefix(prefix) {
            let v = String(row.tag_name.dropFirst(prefix.count))
            guard v.range(of: #"^(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)$"#, options: .regularExpression) != nil,
                  row.assets.contains(where: { $0.name == "\(product)-\(v)-\(suffix)" && $0.size > 0 && $0.state == "uploaded" }) else { continue }
            if newest == nil || v.compare(newest!, options: .numeric) == .orderedDescending { newest = v }
          }
          if rows.count < 100 { break }
          page += 1
        }
        if let newest { result = newest.compare(version, options: .numeric) == .orderedDescending ? "可更新至 \(newest)" : "已是最新可用版本" }
        UserDefaults.standard.set(Date().timeIntervalSince1970, forKey: "release.checked." + channel)
      } catch { newest = nil; result = "无法读取 GitHub 发行信息，请稍后重试" }
      let latest = newest
      let message = result
      await MainActor.run {
        checking = false
        let manual = foregroundCheck
        foregroundCheck = false
        let newer = latest.map { $0.compare(version, options: .numeric) == .orderedDescending } ?? false
        guard manual || (newer && UserDefaults.standard.string(forKey: "release.seen." + channel) != latest) else { return }
        let alert = NSAlert()
        alert.messageText = displayName
        alert.informativeText = "当前版本 \(version)\n" + message
        if newer { alert.addButton(withTitle: "前往 GitHub 下载") }
        alert.addButton(withTitle: "关闭")
        if newer { UserDefaults.standard.set(latest, forKey: "release.seen." + channel) }
        if alert.runModal() == .alertFirstButtonReturn, newer, let latest {
          NSWorkspace.shared.open(URL(string: "https://github.com/madou1217/ai_home/releases/tag/\(prefix)\(latest)")!)
        }
      }
    }
  }
}
