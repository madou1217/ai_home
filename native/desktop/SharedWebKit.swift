import Foundation
import WebKit

/// Shared WebKit infrastructure for trusted local offline HTML surfaces
/// (Translation quick panel and Launcher Porcelain).
///
/// Reuses a single non-persistent `WKWebsiteDataStore` via a weak reference
/// while any local offline surface is active (so surfaces share one WebKit
/// GPU/Networking context), and releases the store automatically once the last
/// local WebView tears down. Untrusted external web previews (such as Lumen URL
/// preview) keep their own isolated non-persistent data store.
enum SharedLocalWebKit {
  private static weak var sharedOfflineDataStore: WKWebsiteDataStore?

  /// Default idle teardown delay (3 minutes). Overridable via
  /// `AIH_WEBVIEW_IDLE_SECONDS` (>= 2s) for live verification.
  static let idleTeardownSeconds: TimeInterval = {
    if let raw = ProcessInfo.processInfo.environment["AIH_WEBVIEW_IDLE_SECONDS"]?
      .trimmingCharacters(in: .whitespacesAndNewlines),
       let parsed = TimeInterval(raw),
       parsed.isFinite,
       parsed >= 2 {
      return parsed
    }
    return 180
  }()

  static func makeOfflineConfiguration() -> WKWebViewConfiguration {
    let store: WKWebsiteDataStore
    if let existing = sharedOfflineDataStore {
      store = existing
    } else {
      store = .nonPersistent()
      sharedOfflineDataStore = store
    }
    let config = WKWebViewConfiguration()
    config.websiteDataStore = store
    config.preferences.javaScriptCanOpenWindowsAutomatically = false
    return config
  }

  /// Explicitly closes the WebKit page proxy so macOS terminates the backing
  /// `com.apple.WebKit.WebContent` XPC process promptly instead of retaining
  /// 40–75 MB in WebKit's suspended process cache.
  static func dispose(_ webView: WKWebView) {
    webView.stopLoading()
    webView.navigationDelegate = nil
    webView.uiDelegate = nil
    webView.removeFromSuperview()
    let closeSelector = Selector(("_close"))
    if webView.responds(to: closeSelector) {
      webView.perform(closeSelector)
    }
  }
}

/// Main-thread idle teardown scheduler shared by native desktop surfaces.
final class IdleTeardownTimer {
  private var workItem: DispatchWorkItem?

  deinit {
    cancel()
  }

  func schedule(after seconds: TimeInterval = SharedLocalWebKit.idleTeardownSeconds, action: @escaping () -> Void) {
    cancel()
    let item = DispatchWorkItem { [weak self] in
      self?.workItem = nil
      action()
    }
    workItem = item
    DispatchQueue.main.asyncAfter(deadline: .now() + max(1, seconds), execute: item)
  }

  func cancel() {
    workItem?.cancel()
    workItem = nil
  }
}
