import SwiftUI
import Charts

struct TireSample: Decodable, Equatable {
    let At: String
    let Raw: [Double]
    var day: String { String(At.prefix(10)) }
}

// One history per open vehicle page. Manual refreshes may overtake an earlier request.
struct TireHistory {
    private var scope = ""
    private var loadedKey: String?
    private var latest: UUID?
    private(set) var rows: [TireSample]?
    private(set) var message: String?

    mutating func begin(scope: String, key: String, force: Bool) -> UUID? {
        if self.scope != scope {
            self = TireHistory()
            self.scope = scope
        }
        if !force && loadedKey == key { return nil }
        let id = UUID()
        latest = id
        return id
    }

    mutating func finish(_ id: UUID, key: String, rows samples: [TireSample]) {
        guard latest == id else { return }
        latest = nil
        loadedKey = key
        message = nil
        let valid = samples.filter { $0.Raw.count == 4 && $0.Raw.allSatisfy { $0.isFinite && $0 > 0 } }
        let daily = Dictionary(valid.map { ($0.day, $0) }, uniquingKeysWith: { $0.At > $1.At ? $0 : $1 })
        rows = Array(daily.values.sorted { $0.day < $1.day }.suffix(30))
    }

    mutating func fail(_ id: UUID, message: String) {
        guard latest == id else { return }
        latest = nil
        self.message = message
    }
}

private enum Wheel: Int, CaseIterable {
    case frontLeft, frontRight, rearLeft, rearRight

    var title: String {
        switch self {
        case .frontLeft: return "左前"
        case .frontRight: return "右前"
        case .rearLeft: return "左后"
        case .rearRight: return "右后"
        }
    }

    var color: Color {
        switch self {
        case .frontLeft: return .forest
        case .frontRight: return .blue
        case .rearLeft: return .orange
        case .rearRight: return .purple
        }
    }
}

struct TireReadings: View, Equatable {
    let values: [Double?]

    var body: some View {
        HStack(spacing: 10) {
            VStack(spacing: 16) {
                reading(.frontLeft)
                reading(.rearLeft)
            }
            Image(systemName: "car.fill")
                .font(.system(size: 48))
                .foregroundStyle(Color.secondary.opacity(0.45))
                .frame(width: 58)
                .accessibilityHidden(true)
            VStack(spacing: 16) {
                reading(.frontRight)
                reading(.rearRight)
            }
        }
        .padding(.vertical, 6)
        .transaction { $0.animation = nil }
    }

    private func reading(_ wheel: Wheel) -> some View {
        let i = wheel.rawValue
        let value = values.indices.contains(i) ? values[i] : nil
        return VStack(spacing: 3) {
            HStack(spacing: 5) {
                Circle().fill(wheel.color).frame(width: 7, height: 7)
                Text(wheel.title).font(.caption).foregroundStyle(.secondary)
            }
            Text(digits(value, 2))
                .font(.system(.title3, design: .rounded, weight: .semibold))
                .monospacedDigit().lineLimit(1).minimumScaleFactor(0.7)
        }
        .frame(maxWidth: .infinity)
        .accessibilityElement(children: .combine)
    }
}

struct TireTrend: View, Equatable {
    let rows: [TireSample]?
    let message: String?

    var body: some View {
        VStack(alignment: .leading, spacing: 8) {
            SectionTitle(title: "胎压趋势", detail: caption)
            ZStack {
                if let rows, !rows.isEmpty {
                    plot(rows)
                } else if let message {
                    Text(message + " 下拉重试").font(.footnote).foregroundStyle(.secondary)
                } else if rows == nil {
                    ProgressView("正在读取胎压记录")
                } else {
                    Label("等待首日胎压采样", systemImage: "chart.xyaxis.line")
                        .font(.footnote).foregroundStyle(.secondary)
                }
            }
            .frame(maxWidth: .infinity)
            .frame(height: 154)
        }
        .padding(.vertical, 6)
        .transaction { $0.animation = nil }
    }

    private var caption: String {
        guard let rows, let first = rows.first, let last = rows.last else { return "今年 · 最近 30 个采样日" }
        if message != nil { return "显示上次记录 · 下拉重试" }
        if rows.count == 1 { return "首个采样日 · " + String(first.day.suffix(5)) }
        return String(first.day.suffix(5)) + " – " + String(last.day.suffix(5))
    }

    private func plot(_ rows: [TireSample]) -> some View {
        let pressures = rows.flatMap(\.Raw)
        let lower = ((pressures.min() ?? 0) * 10).rounded(.down) / 10 - 0.1
        let upper = ((pressures.max() ?? 0) * 10).rounded(.up) / 10 + 0.1
        return Chart {
            ForEach(Wheel.allCases, id: \.rawValue) { wheel in
                ForEach(rows, id: \.day) { row in
                    if rows.count == 1 {
                        PointMark(x: .value("轮位", wheel.title), y: .value("bar", row.Raw[wheel.rawValue]))
                            .foregroundStyle(wheel.color)
                    } else {
                        LineMark(x: .value("日期", row.day), y: .value("bar", row.Raw[wheel.rawValue]),
                                 series: .value("轮位", wheel.title))
                            .foregroundStyle(wheel.color)
                            .lineStyle(StrokeStyle(lineWidth: 2, lineCap: .round))
                    }
                }
            }
        }
        .chartYScale(domain: lower...upper)
        .chartXAxis(rows.count == 1 ? .visible : .hidden)
        .chartLegend(.hidden)
    }
}
