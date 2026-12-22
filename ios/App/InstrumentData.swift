import Foundation

struct InstrumentTire: Decodable {
    let bar: Double?
    let at: Int64?
    let warning, hard: Bool

    // Order shared by the BLE bridge and TeslaMate's live overview.
    static let positions = ["左前", "右前", "左后", "右后"]
    static let missing = InstrumentTire(bar: nil, at: nil, warning: false, hard: false)

    static func wheels(values: [Double?]?, timestamps: [Int64?]?, warnings: [Bool]?) -> [Self] {
        let bars = values ?? []
        let times = timestamps ?? []
        let alerts = warnings ?? []
        return positions.indices.map { index in
            let value = bars.indices.contains(index) ? bars[index] : nil
            return Self(bar: value.flatMap { $0.isFinite && $0 > 0 ? $0 : nil },
                        at: times.indices.contains(index) ? times[index] : nil,
                        warning: alerts.indices.contains(index) && alerts[index], hard: false)
        }
    }

    func ageLabel(_ now: Date) -> String {
        guard bar != nil else { return "无读数" }
        guard let at else { return "时间未知" }
        let age = now.timeIntervalSince1970 - Double(at) / 1000
        guard age >= -2 else { return "时间异常" }
        if age < 60 { return "刚刚" }
        if age < 3600 { return "\(Int(age / 60)) 分前" }
        if age < 86400 { return "\(Int(age / 3600)) 时前" }
        return "\(Int(age / 86400)) 天前"
    }
}

struct PowerSample: Codable, Equatable {
    let time: Int64
    let kw: Double?
    var gap = false
}

struct PowerHistory {
    // A one-minute rolling window, bounded even with much faster future sources.
    static let window: Int64 = 60_000
    private(set) var samples: [PowerSample] = []

    mutating func receive(_ batch: [PowerSample], bluetooth: Bool, now: Int64) {
        guard !batch.isEmpty else { samples.removeAll(); return }
        let valid = batch.filter { $0.time >= now - Self.window && $0.time <= now + 2_000 }
        if bluetooth {
            // Never append an old packet or let repeated timestamps grow history.
            for point in valid {
                if let last = samples.last {
                    if point.time < last.time { continue }
                    if point.time == last.time { samples.removeLast() }
                }
                samples.append(point)
            }
        } else {
            // Replace the window as a unit, including any corrections to intervals.
            samples = []
            for point in valid where point.time > (samples.last?.time ?? Int64.min) {
                samples.append(point)
            }
        }
        samples = Array(samples.suffix(240).filter { $0.time >= now - Self.window })
    }

    func segments(now: Int64, bluetooth: Bool) -> [[PowerSample]] {
        var lines = [[PowerSample]]()
        var last: Int64?
        for point in samples where point.time >= now - Self.window && point.time <= now + 2_000 {
            guard !point.gap, let value = point.kw, value.isFinite else {
                last = nil
                continue
            }
            if last.map({ point.time - $0 > (bluetooth ? 3_000 : 12_000) }) ?? true {
                lines.append([])
            }
            lines[lines.count - 1].append(point)
            last = point.time
        }
        return lines
    }
}
