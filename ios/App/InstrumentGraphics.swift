import SwiftUI

enum InstrumentTheme: String, CaseIterable {
    case minimal = "极简数字"
    case sport = "运动指针"
    case night = "黑夜模式"

    var accent: Color {
        switch self {
        case .minimal: return .glow
        case .sport: return Color(red: 1, green: 0.41, blue: 0.22)
        case .night: return Color(red: 0.94, green: 0.62, blue: 0.30)
        }
    }

    var text: Color { self == .night ? Color(red: 0.91, green: 0.75, blue: 0.54) : .white }
    var drive: Color { self == .minimal ? .cyan : accent }
    var regen: Color { self == .night ? Color(red: 0.42, green: 0.76, blue: 0.52) : .glow }

    @ViewBuilder var background: some View {
        switch self {
        case .night: Color.black
        case .sport:
            LinearGradient(colors: [Color(red: 0.14, green: 0.09, blue: 0.09), Color(red: 0.04, green: 0.04, blue: 0.06)],
                           startPoint: .top, endPoint: .bottom)
        case .minimal:
            RadialGradient(colors: [Color(red: 0.03, green: 0.17, blue: 0.19), Color(red: 0.01, green: 0.035, blue: 0.06)],
                           center: .center, startRadius: 0, endRadius: 390)
        }
    }
}

enum InstrumentDetail: String, CaseIterable {
    case route = "导航与里程"
    case tires = "四轮胎压"
    case power = "功率曲线"
}

struct SportDial: View {
    let speed: Double?
    let tint: Color

    var body: some View {
        GeometryReader { proxy in
            let diameter = min(proxy.size.width, proxy.size.height * 1.18)
            ZStack {
                Canvas { context, size in
                    let radius = diameter * 0.46
                    let pivot = CGPoint(x: size.width / 2, y: size.height * 0.57)
                    func position(_ speed: Double, _ fraction: CGFloat) -> CGPoint {
                        let angle = (150 + speed) * Double.pi / 180
                        return CGPoint(x: pivot.x + radius * fraction * CGFloat(cos(angle)),
                                       y: pivot.y + radius * fraction * CGFloat(sin(angle)))
                    }
                    func arc(_ to: Double) -> Path {
                        var p = Path()
                        p.addArc(center: pivot, radius: radius, startAngle: .degrees(150),
                                 endAngle: .degrees(150 + to), clockwise: false)
                        return p
                    }
                    context.stroke(arc(240), with: .color(.white.opacity(0.16)), lineWidth: 5)
                    for n in stride(from: 0, through: 240, by: 10) {
                        let major = n.isMultiple(of: 60)
                        var tick = Path()
                        tick.move(to: position(Double(n), 0.92))
                        tick.addLine(to: position(Double(n), major ? 0.81 : 0.87))
                        context.stroke(tick, with: .color(.white.opacity(major ? 0.9 : 0.4)), lineWidth: major ? 2 : 1)
                        if major && diameter >= 165 {
                            let label = Text(String(n)).font(.system(size: min(14, diameter * 0.055), weight: .medium))
                                .foregroundColor(.white.opacity(0.76))
                            context.draw(label, at: position(Double(n), 0.70))
                        }
                    }
                    if let speed, speed.isFinite {
                        let value = min(240, max(0, speed))
                        context.stroke(arc(value), with: .color(tint), lineWidth: 5)
                        var needle = Path()
                        needle.move(to: position(value, 0.79))
                        needle.addLine(to: position(value, 1.07))
                        context.stroke(needle, with: .color(.white), style: StrokeStyle(lineWidth: 3, lineCap: .round))
                    }
                }.accessibilityHidden(true)
                VStack(spacing: 0) {
                    Text(digits(speed, 0)).font(.system(size: diameter * 0.26, weight: .bold, design: .rounded))
                        .minimumScaleFactor(0.55)
                    Text("km/h").font(.system(size: max(11, diameter * 0.068), weight: .semibold))
                }.frame(width: diameter * 0.49).offset(y: proxy.size.height * 0.11)
            }
        }
    }
}

struct TireGrid: View {
    let wheels: [InstrumentTire]
    let now: Date
    let theme: InstrumentTheme

    var body: some View {
        VStack(spacing: 6) {
            Label("胎压 · bar", systemImage: "tirepressure").font(.caption.bold()).foregroundStyle(theme.accent)
            ForEach(0..<2, id: \.self) { row in
                HStack(spacing: 6) {
                    wheel(row * 2)
                    wheel(row * 2 + 1)
                }
            }
        }.transaction { $0.animation = nil }
    }

    private func wheel(_ i: Int) -> some View {
        let reading = wheels.indices.contains(i) ? wheels[i] : .missing
        let color: Color = reading.hard ? .red : (reading.warning ? .orange : theme.text)
        let label = InstrumentTire.positions[i]
        return VStack(spacing: 2) {
            HStack(spacing: 2) {
                if reading.warning { Image(systemName: "exclamationmark.triangle.fill") }
                Text(label)
            }.font(.caption.bold())
            Text(digits(reading.bar, 2)).font(.system(size: 22, weight: .bold, design: .rounded))
            Text(reading.ageLabel(now)).font(.caption2).opacity(0.8)
        }
        .foregroundStyle(color).padding(.vertical, 3)
        .frame(maxWidth: .infinity, maxHeight: .infinity)
        .background(color.opacity(reading.warning ? 0.18 : 0.05), in: RoundedRectangle(cornerRadius: 10))
        .overlay { RoundedRectangle(cornerRadius: 10).stroke(color.opacity(reading.warning ? 0.85 : 0)) }
        .accessibilityElement(children: .combine)
        .accessibilityHint(reading.warning ? "车辆胎压告警" : "")
    }
}

struct PowerPlot: View {
    let lines: [[PowerSample]]
    let now: Int64
    let theme: InstrumentTheme
    let bluetooth: Bool

    var body: some View {
        let values = lines.flatMap { $0.compactMap(\.kw) }
        let drive = values.filter { $0 > 0 }.max()
        let regen = values.filter { $0 < 0 }.min().map { abs($0) }
        let peak = max(5, max(drive ?? 0, regen ?? 0))
        VStack(alignment: .leading, spacing: 6) {
            Text(bluetooth ? "功率 · 60 秒" : "区间功率 · 60 秒").font(.caption.bold()).foregroundStyle(theme.accent)
            if values.isEmpty {
                Text("等待功率采样").font(.footnote).frame(maxWidth: .infinity, maxHeight: .infinity)
            } else {
                graph(peak).frame(minHeight: 38).accessibilityHidden(true)
            }
            peakRow("驱动峰值", drive, theme.drive)
            peakRow("回收峰值", regen, theme.regen)
        }
    }

    private func peakRow(_ label: String, _ value: Double?, _ color: Color) -> some View {
        HStack(spacing: 4) {
            Circle().fill(color).frame(width: 6, height: 6)
            Text(label)
            Spacer(minLength: 0)
            Text(digits(value, 1) + " kW").bold()
        }.font(.caption)
    }

    private func graph(_ peak: Double) -> some View {
        Canvas { context, size in
            let zero = size.height / 2
            let width = max(0, size.width - 4)
            func xy(_ sample: PowerSample) -> CGPoint {
                let offset = Double(max(0, now - sample.time)) / Double(PowerHistory.window)
                return CGPoint(x: 2 + width * CGFloat(1 - offset),
                               y: zero - (zero - 3) * CGFloat((sample.kw ?? 0) / peak))
            }
            var axis = Path()
            axis.move(to: CGPoint(x: 0, y: zero))
            axis.addLine(to: CGPoint(x: size.width, y: zero))
            context.stroke(axis, with: .color(theme.text.opacity(0.4)), style: StrokeStyle(lineWidth: 1, dash: [3, 3]))
            // Clip on the zero line so a single transition can include both colors.
            for positive in [true, false] {
                let color = positive ? theme.drive : theme.regen
                var half = context
                half.clip(to: Path(CGRect(x: 0, y: positive ? 0 : zero, width: size.width, height: zero)))
                for samples in lines {
                    guard let first = samples.first, let last = samples.last else { continue }
                    var stroke = Path()
                    stroke.move(to: xy(first))
                    for point in samples.dropFirst() { stroke.addLine(to: xy(point)) }
                    var fill = stroke
                    fill.addLine(to: CGPoint(x: xy(last).x, y: zero))
                    fill.addLine(to: CGPoint(x: xy(first).x, y: zero))
                    fill.closeSubpath()
                    half.fill(fill, with: .color(color.opacity(0.18)))
                    half.stroke(stroke, with: .color(color), style: StrokeStyle(lineWidth: 2, lineJoin: .round))
                    let end = xy(last)
                    half.fill(Path(ellipseIn: CGRect(x: end.x - 2, y: end.y - 2, width: 4, height: 4)), with: .color(color))
                }
            }
        }
    }
}
