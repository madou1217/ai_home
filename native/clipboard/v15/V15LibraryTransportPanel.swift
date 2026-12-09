import AppKit
import Foundation
import QuartzCore

// MARK: - V15 Native Transport Paths & Live Rate Panel (Zero alert blocks, zero border-left bars)

final class V15TransportPathsPanel: NSView {
  override var isFlipped: Bool { true }

  private let summaryLabel = NSTextField(wrappingLabelWithString: "命中通道：探测中…")
  private let inFlightLabel = NSTextField(wrappingLabelWithString: "")
  private let progressTrack = CALayer()
  private let progressFill = CALayer()
  private var cards: [V15TransportPathCard] = []

  private var transports: [LumenTransportStatus] = []
  private var transfer: LumenTransferTelemetry?
  private var isDark = false

  override init(frame frameRect: NSRect) {
    super.init(frame: frameRect)
    wantsLayer = true

    summaryLabel.font = .monospacedSystemFont(ofSize: 11, weight: .medium)
    summaryLabel.isBordered = false
    summaryLabel.drawsBackground = false
    summaryLabel.isEditable = false
    summaryLabel.isSelectable = false
    addSubview(summaryLabel)

    inFlightLabel.font = .monospacedSystemFont(ofSize: 10.5, weight: .regular)
    inFlightLabel.isBordered = false
    inFlightLabel.drawsBackground = false
    inFlightLabel.isEditable = false
    inFlightLabel.isSelectable = false
    inFlightLabel.isHidden = true
    addSubview(inFlightLabel)

    progressTrack.cornerRadius = 3
    progressTrack.isHidden = true
    layer?.addSublayer(progressTrack)

    progressFill.cornerRadius = 3
    progressFill.isHidden = true
    progressTrack.addSublayer(progressFill)
  }

  required init?(coder: NSCoder) { nil }

  func update(status: LumenClipboardStatus?, isDark: Bool) {
    self.isDark = isDark
    self.transports = status?.transports ?? []
    self.transfer = status?.transfer

    let activeLabel = transfer?.activeTransportLabel
      ?? transports.first(where: { $0.isActive })?.displayLabel
      ?? transfer?.activeTransport
      ?? "未命中"
    let rtt = transfer?.activeRttMs ?? transports.first(where: { $0.isActive })?.rttMs ?? 0
    let currentBps = transfer?.currentBps ?? status?.sync.currentBps ?? 0
    let lastBps = transfer?.lastTransferBps ?? 0

    let rateText: String
    if currentBps > 0 {
      rateText = "实时速率 \(LumenFormatters.throughput(currentBps))"
    } else if lastBps > 0 {
      rateText = "最近速率 \(LumenFormatters.throughput(lastBps))"
    } else {
      rateText = "速率 0 B/s"
    }

    var parts: [String] = ["命中通道：\(activeLabel)"]
    if rtt > 0 { parts.append("\(rtt) ms") }
    parts.append(rateText)
    if let lanes = transfer?.activeLanes, lanes > 0 {
      parts.append("\(lanes) 路分片")
    }
    summaryLabel.stringValue = parts.joined(separator: "  ·  ")

    if let flight = transfer?.inFlight {
      let dir = flight.direction == "download" ? "正在接收" : "正在发送"
      let name = (flight.preview?.isEmpty == false) ? flight.preview! : "大文件"
      let done = LumenFormatters.byteCount(flight.bytesTransferred ?? 0)
      let total = LumenFormatters.byteCount(flight.totalBytes ?? 0)
      let speed = LumenFormatters.throughput(flight.currentBps ?? currentBps)
      inFlightLabel.stringValue = "\(dir) \(name) · \(done) / \(total) · \(speed)"
      inFlightLabel.isHidden = false
      progressTrack.isHidden = false
      progressFill.isHidden = false
    } else {
      inFlightLabel.isHidden = true
      progressTrack.isHidden = true
      progressFill.isHidden = true
    }

    rebuildCards()
    applyTheme(isDark: isDark)
    needsLayout = true
  }

  private func rebuildCards() {
    for c in cards {
      c.removeFromSuperview()
    }
    cards.removeAll()
    for t in transports {
      let card = V15TransportPathCard(transport: t, isDark: isDark)
      addSubview(card)
      cards.append(card)
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    let hasActive = transfer?.activeTransport != nil && !(transfer?.activeTransport?.isEmpty ?? true)
    summaryLabel.textColor = hasActive ? p.ink : p.muted
    inFlightLabel.textColor = p.accent
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    progressTrack.backgroundColor = p.line.cgColor
    progressFill.backgroundColor = p.accent.cgColor
    CATransaction.commit()
    for card in cards {
      card.applyTheme(isDark: isDark)
    }
  }

  func layoutForWidth(_ width: CGFloat) -> CGFloat {
    let w = max(240, width)
    var y: CGFloat = 0

    summaryLabel.preferredMaxLayoutWidth = w
    let sumH = max(16, ceil(summaryLabel.sizeThatFits(NSSize(width: w, height: 48)).height))
    summaryLabel.frame = NSRect(x: 0, y: y, width: w, height: sumH)
    y += sumH + 6

    if !inFlightLabel.isHidden {
      inFlightLabel.preferredMaxLayoutWidth = w
      let flH = max(15, ceil(inFlightLabel.sizeThatFits(NSSize(width: w, height: 40)).height))
      inFlightLabel.frame = NSRect(x: 0, y: y, width: w, height: flH)
      y += flH + 4

      let total = max(1, transfer?.inFlight?.totalBytes ?? 1)
      let done = min(total, max(0, transfer?.inFlight?.bytesTransferred ?? 0))
      let ratio = CGFloat(Double(done) / Double(total))
      CATransaction.begin()
      CATransaction.setDisableActions(true)
      progressTrack.frame = CGRect(x: 0, y: y, width: w, height: 5)
      progressFill.frame = CGRect(x: 0, y: 0, width: max(4, floor(w * ratio)), height: 5)
      CATransaction.commit()
      y += 12
    }

    if !cards.isEmpty {
      let gap: CGFloat = 8
      let cols: CGFloat = w >= 420 ? 2 : 1
      let cardW = floor((w - gap * (cols - 1)) / cols)
      let cardH: CGFloat = 46
      for (idx, card) in cards.enumerated() {
        let col = CGFloat(idx % Int(cols))
        let row = CGFloat(idx / Int(cols))
        card.frame = NSRect(
          x: col * (cardW + gap),
          y: y + row * (cardH + gap),
          width: cardW,
          height: cardH
        )
      }
      let rows = ceil(Double(cards.count) / Double(cols))
      y += CGFloat(rows) * cardH + CGFloat(max(0, Int(rows) - 1)) * gap
    }

    let totalH = max(24, y)
    frame = NSRect(x: frame.origin.x, y: frame.origin.y, width: w, height: totalH)
    return totalH
  }
}

private final class V15TransportPathCard: NSView {
  override var isFlipped: Bool { true }

  private let transport: LumenTransportStatus
  private let bgLayer = CALayer()
  private let titleLabel = NSTextField(labelWithString: "")
  private let badgeLabel = NSTextField(labelWithString: "")
  private let detailLabel = NSTextField(labelWithString: "")
  private var isDark = false

  init(transport: LumenTransportStatus, isDark: Bool) {
    self.transport = transport
    self.isDark = isDark
    super.init(frame: .zero)
    wantsLayer = true

    bgLayer.cornerRadius = 8
    bgLayer.borderWidth = 1
    layer?.addSublayer(bgLayer)

    titleLabel.stringValue = transport.displayLabel
    titleLabel.font = .systemFont(ofSize: 11.5, weight: .semibold)
    titleLabel.lineBreakMode = .byTruncatingTail
    titleLabel.isBordered = false
    titleLabel.drawsBackground = false
    titleLabel.isEditable = false
    titleLabel.isSelectable = false
    addSubview(titleLabel)

    badgeLabel.stringValue = Self.badgeText(for: transport)
    badgeLabel.font = .monospacedSystemFont(ofSize: 10, weight: .medium)
    badgeLabel.alignment = .right
    badgeLabel.isBordered = false
    badgeLabel.drawsBackground = false
    badgeLabel.isEditable = false
    badgeLabel.isSelectable = false
    addSubview(badgeLabel)

    var metaParts: [String] = []
    if let rtt = transport.rttMs, rtt > 0 {
      metaParts.append("\(rtt) ms")
    }
    if let bps = transport.throughputBps, bps > 0 {
      metaParts.append(LumenFormatters.throughput(bps))
    }
    if let detail = transport.detail, !detail.isEmpty {
      metaParts.append(detail)
    } else if let ep = transport.endpoint, !ep.isEmpty {
      metaParts.append(ep)
    } else {
      metaParts.append("-")
    }
    let metaText = metaParts.joined(separator: " · ")
    detailLabel.stringValue = metaText
    detailLabel.font = .systemFont(ofSize: 10, weight: .regular)
    detailLabel.lineBreakMode = .byTruncatingTail
    detailLabel.isBordered = false
    detailLabel.drawsBackground = false
    detailLabel.isEditable = false
    detailLabel.isSelectable = false
    addSubview(detailLabel)

    toolTip = [transport.displayLabel, transport.endpoint, transport.detail]
      .compactMap { $0 }
      .filter { !$0.isEmpty }
      .joined(separator: " · ")

    applyTheme(isDark: isDark)
  }

  required init?(coder: NSCoder) { nil }

  private static func badgeText(for t: LumenTransportStatus) -> String {
    if t.isActive { return "命中" }
    switch t.state {
    case "ready": return "就绪"
    case "standby": return "待命"
    case "logged_out": return "待登录"
    default: return t.available ? "可用" : "不可达"
    }
  }

  func applyTheme(isDark: Bool) {
    self.isDark = isDark
    let p = V15LibTokens.palette(isDark: isDark)
    let activeGreen = NSColor.systemGreen
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    if transport.isActive {
      bgLayer.backgroundColor = activeGreen.withAlphaComponent(isDark ? 0.14 : 0.09).cgColor
      bgLayer.borderColor = activeGreen.withAlphaComponent(0.55).cgColor
    } else if transport.state == "ready" {
      bgLayer.backgroundColor = p.accent.withAlphaComponent(isDark ? 0.12 : 0.07).cgColor
      bgLayer.borderColor = p.accent.withAlphaComponent(0.42).cgColor
    } else {
      bgLayer.backgroundColor = p.panel.withAlphaComponent(transport.available ? 0.65 : 0.35).cgColor
      bgLayer.borderColor = p.line.cgColor
    }
    CATransaction.commit()

    titleLabel.textColor = transport.available || transport.isActive ? p.ink : p.muted
    badgeLabel.textColor = transport.isActive ? activeGreen : (transport.state == "ready" ? p.accent : p.muted)
    detailLabel.textColor = p.muted
  }

  override func layout() {
    super.layout()
    CATransaction.begin()
    CATransaction.setDisableActions(true)
    bgLayer.frame = bounds
    CATransaction.commit()

    let padX: CGFloat = 9
    let badgeW: CGFloat = 46
    titleLabel.frame = NSRect(x: padX, y: 6, width: max(60, bounds.width - padX * 2 - badgeW - 6), height: 15)
    badgeLabel.frame = NSRect(x: bounds.width - padX - badgeW, y: 6, width: badgeW, height: 15)
    detailLabel.frame = NSRect(x: padX, y: 24, width: max(60, bounds.width - padX * 2), height: 14)
  }
}
