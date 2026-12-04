import AppKit
import Darwin

/// The standalone app and the supervised translation helper both expose Lumen.
/// Only one of them may own its windows. A second host submits a typed UI intent.
struct LumenOpenIntent: Codable {
  enum Kind: String, Codable { case workspace, orbit, toggle, prepare }
  let kind: Kind
  var selection: String? = nil
}

final class LumenInstance {
  static let shared = LumenInstance()
  private let portName = "com.meadeo.aihome.lumen.open.v1" as CFString
  private var port: CFMessagePort?
  private var ownerFD: Int32 = -1
  private(set) var isOpeningExplicitly = false
  func openExplicitly(_ show: () -> Void) {
    let previous = isOpeningExplicitly
    isOpeningExplicitly = true
    defer { isOpeningExplicitly = previous }
    show()
  }

  private var receive: ((LumenOpenIntent) -> Void)?

  func bind(workspace: @escaping () -> V15LibraryWindow?, orbit: @escaping () -> V15OrbitController?) {
    receive = { intent in
      switch intent.kind {
      case .prepare: break
      case .workspace: workspace()?.show(selectingItemID: intent.selection)
      case .orbit: orbit()?.show()
      case .toggle: orbit()?.toggle()
      }
    }
  }

  enum Result { case local, forwarded, unavailable }

  func isLocal(_ intent: LumenOpenIntent) -> Bool { resolve(intent) == .local }

  func resolve(_ intent: LumenOpenIntent) -> Result {
    precondition(Thread.isMainThread)
    if port != nil { return .local }
    let directory = FileManager.default.homeDirectoryForCurrentUser
      .appendingPathComponent("Library/Application Support/com.meadeo.aihome/lumen-instance")
    do {
      try FileManager.default.createDirectory(at: directory, withIntermediateDirectories: true,
                                              attributes: [.posixPermissions: 0o700])
    } catch { return .unavailable }
    let fd = Darwin.open(directory.appendingPathComponent("owner.lock").path,
                         O_CREAT | O_RDWR | O_NOFOLLOW | O_CLOEXEC, 0o600)
    guard fd >= 0 else { return .unavailable }
    defer { if ownerFD != fd { Darwin.close(fd) } }
    guard let data = try? JSONEncoder().encode(intent) else { return .unavailable }
    let deadline = ProcessInfo.processInfo.systemUptime + 3
    repeat {
      if flock(fd, LOCK_EX | LOCK_NB) == 0 {
        let callback: CFMessagePortCallBack = { _, _, bytes, _ in
          guard let bytes, CFDataGetLength(bytes) <= 4096,
                let intent = try? JSONDecoder().decode(LumenOpenIntent.self, from: bytes as Data),
                let receive = LumenInstance.shared.receive else { return nil }
          LumenInstance.shared.openExplicitly { receive(intent) }
          return Unmanaged.passRetained(Data([1]) as CFData)
        }
        guard let local = CFMessagePortCreateLocal(nil, portName, callback, nil, nil) else { return .unavailable }
        ownerFD = fd
        port = local
        CFMessagePortSetDispatchQueue(local, .main)
        return .local
      }
      guard errno == EWOULDBLOCK || errno == EAGAIN else { return .unavailable }
      if let remote = CFMessagePortCreateRemote(nil, portName) {
        var reply: Unmanaged<CFData>?
        let status = CFMessagePortSendRequest(remote, 1, data as CFData, 1, 2,
                                              CFRunLoopMode.defaultMode.rawValue, &reply)
        if status == kCFMessagePortSuccess, let response = reply?.takeRetainedValue(),
           (response as Data) == Data([1]) { return .forwarded }
        // A transmitted toggle must not be replayed after an ambiguous timeout.
        if status == kCFMessagePortReceiveTimeout { return .unavailable }
      }
      Thread.sleep(forTimeInterval: 0.05)
    } while ProcessInfo.processInfo.systemUptime < deadline
    return .unavailable
  }
}
