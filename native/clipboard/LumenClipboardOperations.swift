import Foundation

private struct ClipboardReceipt: Decodable {
  let kind: String?
  let pending: Bool?
  let operationId: String?
  let retryAfterMs: Int?
  let ok: Bool?
}

// Never redirect an authenticated command or a receipt lookup, even locally.
private final class ClipboardCommandDelegate: NSObject, URLSessionTaskDelegate {
  func urlSession(_ session: URLSession, task: URLSessionTask, willPerformHTTPRedirection response: HTTPURLResponse,
                  newRequest request: URLRequest, completionHandler: @escaping (URLRequest?) -> Void) {
    completionHandler(nil)
  }
}

extension LumenClipboardAPIClient {
  func triggerSync(completion: @escaping (Result<Void, Error>) -> Void) {
    submit(path: "/sync-run", kind: "clipboard_sync", timeout: 130) { result in
      completion(result.map { _ in () })
    }
  }

  func probeTransports(completion: @escaping (Result<LumenProbeTransportsResponse, Error>) -> Void) {
    submit(path: "/transports/probe", kind: "clipboard_probe", timeout: 45) { result in
      completion(result.flatMap { data in
        guard let probe = try? JSONDecoder().decode(LumenProbeTransportsResponse.self, from: data),
              probe.transports?.isEmpty == false else { return .failure(APIError.invalidPayload) }
        return .success(probe)
      })
    }
  }

  // A POST can finish immediately (including on a legacy server). Once accepted,
  // only read that same receipt. Never retry a command after an ambiguous failure.
  private func submit(path: String, kind: String, timeout: UInt64, completion: @escaping (Result<Data, Error>) -> Void) {
    let revision = endpointRevision
    Task { @MainActor in
      let config = URLSessionConfiguration.ephemeral
      config.requestCachePolicy = .reloadIgnoringLocalCacheData
      config.urlCache = nil
      config.httpCookieStorage = nil
      config.urlCredentialStorage = nil
      let session = URLSession(configuration: config, delegate: ClipboardCommandDelegate(), delegateQueue: nil)
      let deadline = Task {
        try await Task.sleep(nanoseconds: timeout * 1_000_000_000)
        session.invalidateAndCancel()
      }
      defer {
        deadline.cancel()
        session.invalidateAndCancel()
      }
      let end = DispatchTime.now() + .seconds(Int(timeout))
      var id: String?
      var delay = 35
      do {
        while true {
          guard revision == endpointRevision else { throw URLError(.cancelled) }
          guard DispatchTime.now() < end else { throw URLError(.timedOut) }
          let query = id.map { URLQueryItem(name: "operationId", value: $0) } ?? URLQueryItem(name: "async", value: "1")
          guard let request = authorizedRequest(path: path, method: id == nil ? "POST" : "GET", queryItems: [query],
                                                jsonBody: id == nil ? [:] : nil, timeout: id == nil ? 30 : 5) else {
            throw APIError.unconfigured
          }
          let (data, response) = try await session.data(for: request)
          guard revision == endpointRevision else { throw URLError(.cancelled) }
          guard DispatchTime.now() < end else { throw URLError(.timedOut) }
          let status = (response as? HTTPURLResponse)?.statusCode ?? 0
          guard status == 200 || status == 202 else { throw APIError.httpStatus(status, Self.parseErrorMessage(data)) }
          guard let receipt = try? JSONDecoder().decode(ClipboardReceipt.self, from: data),
                id == nil || receipt.operationId == id else { throw APIError.invalidPayload }
          if status == 200 {
            guard receipt.pending != true, receipt.ok == true else { throw APIError.invalidPayload }
            completion(.success(data))
            return
          }
          guard receipt.pending == true, receipt.kind == kind, let token = receipt.operationId,
                token.utf8.count == 32, token.utf8.allSatisfy({ (48...57).contains($0) || (97...102).contains($0) }) else {
            throw APIError.invalidPayload
          }
          id = token
          let wait = min(1000, max(delay, receipt.retryAfterMs ?? 35))
          try await Task.sleep(nanoseconds: UInt64(wait) * 1_000_000)
          delay = min(280, delay * 2)
        }
      } catch {
        completion(.failure(error))
      }
    }
  }
}
